package runner

// Control is older than this AgentBus. A machine that asks to join, a runner at
// its start and one left up while control goes back all ask the one rule here
// (OldControlOf), and say the one line (OldControl.Error).
//
// It works with controls already released, which cannot be told of a newer
// runner. They refuse one with the runner protocol they speak, in the same
// words since 0.6.0 (jobs.ControlProtocol); that number decides. Their answer
// holds no release, so the line takes it from the first line of their guide,
// which every caller may read. That names control in the line and decides nothing.
//
// A runner waits for control to be updated, as it waits for one that is away,
// and says so once (Runner.old). A runner that stopped instead would be
// started again by its service manager until that gave up (systemd: five
// times in ten seconds), and then a person would have to start it by hand on
// each machine after they updated control. Up's built-in runner
// (Config.GiveUp) stops at its start: up starts it from its own program, so an
// older control means another up has taken over, which starts a runner of its
// own, and nothing else would end this one's wait (waitDown).

import (
	"context"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"

	"github.com/staysup/agentbus/clock"
	"github.com/staysup/agentbus/jobs"
)

// OldControl says control is older than this AgentBus and is to be updated
// first. Control and Mine are the two releases, "" for one not known.
type OldControl struct{ URL, Control, Mine string }

// Error is the line a person reads: fixed words, and nothing control said but
// a release's shape (releaseShape).
func (o *OldControl) Error() string {
	is, than := "older", "this AgentBus"
	if o.Control != "" {
		is = "AgentBus " + o.Control + ", older"
	}
	if o.Mine != "" {
		than = "this one (" + o.Mine + ")"
		if o.Control == "" {
			than = "this AgentBus (" + o.Mine + ")"
		}
	}
	return "control at " + o.URL + " is " + is + " than " + than + ": upgrade control first"
}

// OldControlOf is the rule: what control at url answered a call of the runner
// protocol says it is older than this AgentBus, of version mine, or nil. A 2xx
// says it by the release it carries (refuseControl), a 400 by the protocol
// control speaks. Any other answer says nothing of it, another 400 too.
func OldControlOf(ctx context.Context, c *http.Client, url string, status int, version, why, mine string) *OldControl {
	switch {
	case status/100 == 2:
		if !refuseControl(version, mine) {
			return nil
		}
	case status == http.StatusBadRequest:
		if p, ok := jobs.ControlProtocol(why); !ok || p >= jobs.ProtocolVersion {
			return nil
		}
		version = guideVersion(ctx, c, url)
	default:
		return nil
	}
	o := &OldControl{URL: url}
	if _, ok := parseRelease(mine); ok && releaseShape.MatchString(mine) {
		o.Mine = mine
	}
	// A release that does not read as the older one is not named as it.
	if releaseShape.MatchString(version) && (o.Mine == "" || controlOlder(version, mine)) {
		o.Control = version
	}
	return o
}

// OlderControlAt says the control at url is a release older than mine, by its
// guide, or nil: for a control that has no such call as the one it was asked.
func OlderControlAt(ctx context.Context, c *http.Client, url, mine string) *OldControl {
	v := guideVersion(ctx, c, url)
	if !releaseShape.MatchString(v) || !controlOlder(v, mine) {
		return nil
	}
	return &OldControl{URL: url, Control: v, Mine: mine}
}

// OldControlWithout says the control at url is an older one that has no such
// route as it was asked, as its answer shows (NoRoute), or nil. This AgentBus
// needs no release of its own for that: a build that names none is newer too.
func OldControlWithout(ctx context.Context, c *http.Client, url string, status int, why, mine string) *OldControl {
	if !NoRoute(status, why) {
		return nil
	}
	v := guideVersion(ctx, c, url)
	if !releaseShape.MatchString(v) {
		return nil
	}
	if _, ok := parseRelease(mine); !ok || !releaseShape.MatchString(mine) {
		return &OldControl{URL: url, Control: v}
	}
	if !controlOlder(v, mine) {
		return nil
	}
	return &OldControl{URL: url, Control: v, Mine: mine}
}

// NoRoute reports whether control's answer to a call that carries no token is
// that of a path it does not have: every release asks for a token there first
// (api, serve), in these words.
func NoRoute(status int, why string) bool {
	return status == http.StatusUnauthorized && why == "a valid bearer token is required"
}

// releaseShape is a release as a line may name it.
var releaseShape = regexp.MustCompile(`^[0-9]{1,5}\.[0-9]{1,5}\.[0-9]{1,5}(-[0-9A-Za-z.]{1,32})?$`)

// The first line of control's guide (GET /docs/llms.txt; api, guide), around
// its release, as every release up to 0.7.8 writes it.
const guideBefore, guideAfter = "# AgentBus ", ": the guide\n"

// guideVersion is the release control's guide names, or "". It sends no token:
// the guide needs none. c's own limit bounds it.
func guideVersion(ctx context.Context, c *http.Client, url string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"/docs/llms.txt", nil)
	if err != nil {
		return ""
	}
	resp, err := c.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 128))
	rest, ok := strings.CutPrefix(string(b), guideBefore)
	if !ok {
		return ""
	}
	v, _, ok := strings.Cut(rest, guideAfter)
	if !ok {
		return ""
	}
	return v
}

// refusal is what control refuses a take or a runner's own beat with. callLimit
// reads a refusal of this runner's protocol into it also from a control before
// 0.7.2, whose replies carry no mark of control's (jobs.FromControl).
type refusal struct{ jobs.StaleReport }

// saidOld is what a runner has said of a control older than itself: said is
// nil while control is not.
type saidOld struct {
	mu   sync.Mutex
	said *OldControl
}

// olderControl asks OldControlOf of an answer, and says the line when it is
// the first to find control older: once, until an answer says it is not.
func (r *Runner) olderControl(ctx context.Context, status int, version, why string) *OldControl {
	r.old.mu.Lock()
	defer r.old.mu.Unlock()
	if r.old.said != nil && status == http.StatusBadRequest {
		// Known and named already: the guide is not read again.
		if p, ok := jobs.ControlProtocol(why); ok && p < jobs.ProtocolVersion {
			return r.old.said
		}
	}
	o := OldControlOf(ctx, r.client(), r.cfg.Queue, status, version, why, r.cfg.Version)
	if o == nil && (status/100 == 2 || status == http.StatusBadRequest) {
		// Control answered and is not older: what it says now stands, so
		// another 400 is never read as the older control before it.
		r.old.said = nil
	}
	if o == nil || r.old.said != nil || ctx.Err() != nil {
		return o
	}
	r.old.said = o
	line := o.Error()
	switch {
	case r.cfg.GiveUp == nil:
		line += ". This runner waits, and goes on by itself then"
	case !r.started:
		return o // up's runner stops with the line (Enroll)
	}
	r.cfg.Logf("%s", line)
	if r.cfg.Say != nil {
		r.cfg.Say("%s", line)
	}
	return o
}

// oldNow is what this runner said of an older control, nil while control fits.
func (r *Runner) oldNow() *OldControl {
	r.old.mu.Lock()
	defer r.old.mu.Unlock()
	return r.old.said
}

// controlFits notes that control took a take or a beat of this runner's.
func (r *Runner) controlFits() {
	r.old.mu.Lock()
	r.old.said = nil
	r.old.mu.Unlock()
}

// waitOlder waits the take loops' retry (r.down) at a start that found control
// older, and says false when this runner does not wait: it stops, or it is
// up's built-in one.
func (r *Runner) waitOlder(ctx context.Context) bool {
	if ctx.Err() != nil || r.cfg.GiveUp != nil {
		return false
	}
	wait, _ := r.down.failed(clock.Now())
	return r.pause(ctx, wait)
}
