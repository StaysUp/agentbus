package gitmirror

// The remote's side: the mirror as a git client of the remote, with the
// credential handle the edge made (Remote.Client).

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	git "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/config"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/client"
	"github.com/go-git/go-git/v6/plumbing/protocol/packp"
	"github.com/go-git/go-git/v6/plumbing/transport"
	"github.com/go-git/go-git/v6/storage"
)

// remoteName is the remote's name in go-git's remote config, which it
// checks a push and a fetch against.
const remoteName = "remote"

func remoteOf(st storage.Storer, r Remote) *git.Remote {
	return git.NewRemote(st, &config.RemoteConfig{Name: remoteName, URLs: []string{r.URL}})
}

func options(c *http.Client) []client.Option { return []client.Option{client.WithHTTPClient(c)} }

// fetch brings st up to the remote: its branches and tags, forced and
// pruned, and its HEAD, as the remote has them now. Under the mirror's
// lock: it moves the mirror's refs, to what the remote shows.
func (m *Mirrors) fetch(ctx context.Context, st storage.Storer, r Remote) error {
	rem := remoteOf(st, r)
	refs, err := rem.ListContext(ctx, &git.ListOptions{ClientOptions: options(r.Client)})
	if errors.Is(err, transport.ErrEmptyRemoteRepository) {
		return nil
	}
	if err != nil {
		return err
	}
	err = rem.FetchContext(ctx, &git.FetchOptions{
		RemoteName:    remoteName,
		RefSpecs:      []config.RefSpec{"+refs/heads/*:refs/heads/*", "+refs/tags/*:refs/tags/*"},
		Prune:         true,
		Tags:          plumbing.NoTags,
		ClientOptions: options(r.Client),
	})
	if err != nil && !errors.Is(err, git.NoErrAlreadyUpToDate) && !errors.Is(err, transport.ErrEmptyRemoteRepository) {
		return err
	}
	m.mu.Lock()
	between := m.testBeforeHead
	m.mu.Unlock()
	if between != nil {
		between()
	}
	for _, ref := range refs {
		if ref.Name() == plumbing.HEAD && ref.Type() == plumbing.SymbolicReference {
			return st.SetReference(plumbing.NewSymbolicReference(plumbing.HEAD, ref.Target()))
		}
	}
	return nil
}

// unreadable says the remote answered that the repository is not there,
// or that the credential cannot read it.
func unreadable(err error) bool {
	return errors.Is(err, transport.ErrRepositoryNotFound) || errors.Is(err, transport.ErrAuthenticationRequired) ||
		errors.Is(err, transport.ErrAuthorizationFailed)
}

// answers notes how the remote answered the last request sent through it:
// its status, or one of the values below. Only the status: never a header
// or the body.
type answers struct {
	base http.RoundTripper
	last atomic.Int64
}

const (
	noAnswer = 0  // it left, and no answer came
	keptBack = -1 // it never left (neverLeft)
	noneYet  = -2 // no request was made
)

// answersOf is c with its transport's answers noted.
func answersOf(c *http.Client) (*http.Client, *answers) {
	a := &answers{base: http.DefaultTransport}
	if c.Transport != nil {
		a.base = c.Transport
	}
	a.last.Store(noneYet)
	hc := *c
	hc.Transport = a
	return &hc, a
}

func (a *answers) RoundTrip(r *http.Request) (*http.Response, error) {
	a.last.Store(noAnswer)
	resp, err := a.base.RoundTrip(r)
	switch {
	case err == nil:
		a.last.Store(int64(resp.StatusCode))
	case neverLeft(err):
		a.last.Store(keptBack)
	}
	return resp, err
}

// refusal is why the last request got nothing AgentBus takes, in fixed
// words chosen by its status alone, or "" when it was answered 2xx.
func (a *answers) refusal(ctx context.Context) string {
	switch s := a.last.Load(); {
	case s == http.StatusUnauthorized:
		return whyToken
	case s == http.StatusForbidden:
		return whyRequest
	case s == http.StatusNotFound:
		return whyUnread
	case s >= 200 && s <= 299:
		return ""
	case s == noneYet:
		return whyMirror // the mirror itself failed, before the remote was asked
	case s == keptBack:
		return whyNotAsked
	case s != noAnswer:
		return whyAnswer
	case ctx.Err() != nil:
		return whyEnded
	}
	return whyRemote
}

// refresh brings key's mirror up to the remote, under its lock, making it
// when there is none. An answer that the repository is not there, or not
// readable with the credential, removes the mirror: what removes an unused
// mirror is that, and Forget. ok false: w was answered.
func (m *Mirrors) refresh(ctx context.Context, w http.ResponseWriter, r Remote, gen uint64) (Outcome, bool) {
	var err error
	var ans *answers
	r.Client, ans = answersOf(r.Client)
	m.locked(r.Key, func() {
		if !m.exists(r.Key) {
			err = m.make(ctx, r, gen)
			return
		}
		st, serr := m.mirror(r.Key, gen)
		if serr != nil {
			err = serr
			return
		}
		err = m.fetch(ctx, st, r)
		_ = st.Close()
		if unreadable(err) {
			m.drop(r.Key)
		}
	})
	if err != nil && m.genOf(r.Key) != gen {
		err = errGone // forgotten meanwhile: its writes were refused
	}
	switch {
	case err == nil:
		return Outcome{}, true
	case errors.Is(err, errFull):
		return fail(w, http.StatusInsufficientStorage, whyFull), false
	case errors.Is(err, errGone):
		return fail(w, http.StatusConflict, whyGone), false
	case unreadable(err):
		return fail(w, http.StatusNotFound, cmp.Or(ans.refusal(ctx), whyUnread)), false
	}
	return fail(w, http.StatusBadGateway, cmp.Or(ans.refusal(ctx), whyKept)), false
}

// sentTracker notes whether a push's commands and pack were sent (a
// receive-pack POST is what can move the remote's branch), and keeps the
// first bytes of the remote's answer to it: its report.
type sentTracker struct {
	base http.RoundTripper
	sent atomic.Bool

	mu    sync.Mutex
	reply bytes.Buffer
	over  bool  // the answer was longer than maxReply: not read
	ended bool  // the answer's read reached its end
	end   error // how it ended: nil for a clean EOF
}

// neverLeft says err is the Client transport's word that its request never
// left (an error with NotSent() true, such as the edge's when its secret
// was refused before the round trip): a push not sent is rejected.
func neverLeft(err error) bool {
	var ns interface{ NotSent() bool }
	return err != nil && errors.As(err, &ns) && ns.NotSent()
}

// maxReply bounds the answer kept: a report of one command, with the
// remote's progress beside it on side-band 2.
const maxReply = 1 << 20

func (s *sentTracker) RoundTrip(r *http.Request) (*http.Response, error) {
	push := r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/git-receive-pack")
	resp, err := s.base.RoundTrip(r)
	if push && !neverLeft(err) {
		s.sent.Store(true)
	}
	if push && err == nil {
		resp.Body = &teeBody{ReadCloser: resp.Body, s: s}
	}
	return resp, err
}

type teeBody struct {
	io.ReadCloser
	s *sentTracker
}

func (t *teeBody) Read(p []byte) (int, error) {
	n, err := t.ReadCloser.Read(p)
	t.s.mu.Lock()
	if t.s.reply.Len()+n > maxReply {
		t.s.over = true
	} else {
		t.s.reply.Write(p[:n])
	}
	if err != nil && !t.s.ended {
		t.s.ended = true
		if err != io.EOF {
			t.s.end = err
		}
	}
	t.s.mu.Unlock()
	return n, err
}

// Close reads what go-git left of the answer, up to maxReply, so how the
// read ends is known: a reply whose report go-git decoded is complete
// only if the rest of it ends cleanly too.
func (t *teeBody) Close() error {
	buf := make([]byte, 32<<10)
	for {
		t.s.mu.Lock()
		stop := t.s.ended || t.s.over
		t.s.mu.Unlock()
		if stop {
			break
		}
		if _, err := t.Read(buf); err != nil {
			break
		}
	}
	return t.ReadCloser.Close()
}

// The push's outcome is outcome's, over the remote's report decoded
// strictly and go-git's error (report.go); nothing sent is rejected, in
// words of its own (whyNotSent), with why the remote would not give its
// refs when that is what stopped it: the remote never saw the push.
// Nothing read later changes it.
func (m *Mirrors) pushUp(ctx context.Context, stage *staging, r Remote, c *packp.Command) (push, why string) {
	src := plumbing.ReferenceName("refs/agentbus/pending/" + random())
	track := plumbing.ReferenceName("refs/remotes/" + remoteName + "/" + src.String())
	if stage.st.SetReference(plumbing.NewHashReference(src, c.New)) != nil ||
		stage.st.SetReference(plumbing.NewHashReference(track, c.Old)) != nil {
		return PushRejected, whyRejected
	}
	hc, ans := answersOf(r.Client)
	tr := &sentTracker{base: ans}
	hc.Transport = tr
	err := remoteOf(stage.st, r).PushContext(ctx, &git.PushOptions{
		RemoteName:     remoteName,
		RefSpecs:       []config.RefSpec{config.RefSpec(src.String() + ":" + c.Name.String())},
		ForceWithLease: &git.ForceWithLease{RefName: c.Name, Hash: c.Old},
		ClientOptions:  options(hc),
	})
	if !tr.sent.Load() {
		// The remote was asked for its refs first: when that is what it
		// refused, say so.
		if why := ans.refusal(ctx); why != "" && ans.last.Load() >= noAnswer {
			return PushRejected, whyNotSent + ": " + why
		}
		return PushRejected, whyNotSent
	}
	rep, valid := tr.report()
	push, why = outcome(rep, valid, c.Name.String(), kindOf(err))
	// A status that refuses the push is no report, so whether it moved the
	// branch stays unknown; the words add what the status says.
	if s := ans.refusal(ctx); push == PushUnknown && (s == whyToken || s == whyRequest) {
		why += ": " + s
	}
	return push, why
}

// errNotEnded: the answer's read never reached its end.
var errNotEnded = errors.New("gitmirror: the answer was not read to its end")

// report is the remote's answer to the push, decoded (decodeReport) with
// how its read ended.
func (s *sentTracker) report() (report, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.over {
		return report{}, false
	}
	end := s.end
	if !s.ended {
		end = errNotEnded
	}
	return decodeReport(s.reply.Bytes(), end)
}

// fetchRef brings the mirror's ref up to the remote's: the ordinary fetch
// of one branch after a push the remote took. Under the mirror's lock. Its
// error is not the push's: the mirror stays behind until the next fetch.
func (m *Mirrors) fetchRef(ctx context.Context, r Remote, gen uint64, ref plumbing.ReferenceName) {
	st, err := m.mirror(r.Key, gen)
	if err != nil {
		return
	}
	defer st.Close()
	_ = remoteOf(st, r).FetchContext(ctx, &git.FetchOptions{
		RemoteName:    remoteName,
		RefSpecs:      []config.RefSpec{config.RefSpec("+" + ref.String() + ":" + ref.String())},
		Tags:          plumbing.NoTags,
		ClientOptions: options(r.Client),
	})
}
