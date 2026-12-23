//go:build integration

package gitmirror

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/staysup/agentbus/testwait"
)

// P2 (review 8): a report takes a push only with exactly one status line,
// for the pushed ref, its first word ok, and no ng line. The remote
// answers three reports go-git reads as taken: ok then "ng <ref> ok"; ok
// for the ref and ok for one not pushed; ok for the ref and an ng for
// another. Each ends unknown, saying the answer contradicts itself, and
// the mirror fetches nothing. On round 8 the first ok line decided, and
// each was accepted (upstream.go:184).
func TestReportWithMoreLinesIsNotAccepted(t *testing.T) {
	u := newUpstream(t)
	u.repo(t)
	b := newBox(t, u)
	dir := t.TempDir()
	clone := filepath.Join(dir, "c")
	run(t, dir, "clone", "-q", b.url(), clone)
	run(t, clone, "checkout", "-q", "-b", "agent/w")
	const ref = "refs/heads/agent/w"
	for i, c := range []struct{ name, lines string }{
		{"ok then ng ok", pktLine("ok "+ref+"\n") + pktLine("ng "+ref+" ok\n")},
		{"another ref", pktLine("ok "+ref+"\n") + pktLine("ok refs/heads/agent/other\n")},
		{"an ng of another", pktLine("ok "+ref+"\n") + pktLine("ng refs/heads/agent/other ok\n")},
	} {
		u.mu.Lock()
		u.answer = func(w http.ResponseWriter) bool {
			w.Header().Set("Content-Type", "application/x-git-receive-pack-result")
			io.WriteString(w, pktLine("unpack ok\n")+c.lines+"0000")
			return true
		}
		u.mu.Unlock()
		commit(t, clone, "w"+strconv.Itoa(i), c.name)
		out, ok := try(t, clone, "push", "origin", "agent/w")
		want := whyContradicts
		if strings.Contains(c.lines, " ok\n") && strings.Contains(c.lines, "ng ") {
			want = whyUnknown // "ng <ref> ok" is no report-status (review 11)
		}
		if ok || !strings.Contains(out, want) {
			t.Errorf("%s: the box: %v %s", c.name, ok, out)
		}
		if got := b.last(); got.Push != PushUnknown || got.Why != want {
			t.Errorf("%s: recorded as %+v", c.name, got)
		}
		if _, ok := try(t, b.mirror("r"), "rev-parse", "-q", "--verify", ref); ok {
			t.Errorf("%s: the mirror fetched agent/w", c.name)
		}
	}
}

// P2 (review 8): a request reads the generation as it arrives, before it
// waits for a place. With one place, a clone of another repository holds
// it at the remote; a fetch of o/r waits for a place; the integration is
// forgotten; then both go on. Neither makes a mirror again: no path is
// left. On round 8 the waiting fetch read the generation after Forget,
// found no mirror, and made it again (gitmirror.go:287).
func TestRequestQueuedAcrossForgetMakesNoMirror(t *testing.T) {
	u := newUpstream(t)
	u.repo(t)
	u.repoNamed(t, "s")
	b := newBoxWith(t, u, func(m *Mirrors) { m.slots = make(chan struct{}, 1) })
	dir := t.TempDir()
	clone := filepath.Join(dir, "c")
	run(t, dir, "clone", "-q", b.url(), clone)
	gate := make(chan struct{})
	u.mu.Lock()
	u.gate = gate
	u.asked = nil
	u.mu.Unlock()
	holding := pushAsync(t, dir, "clone", "-q", b.srv.URL+"/o/s.git", filepath.Join(dir, "s"))
	testwait.Until(t, "the other clone holds the place at the remote", func() bool { return u.infoRefsAsked() == 1 })
	waiting := pushAsync(t, clone, "fetch", "-q")
	testwait.Until(t, "the fetch waits for a place", func() bool { return b.m.waiting.Load() == 1 })
	if err := b.m.Forget("it"); err != nil {
		t.Fatal(err)
	}
	u.mu.Lock()
	u.gate = nil
	u.mu.Unlock()
	close(gate)
	for _, ch := range []<-chan pushed{holding, waiting} {
		if got := testwait.Recv(t, "a request ends", ch); got.ok {
			t.Errorf("a request across Forget worked: %s", got.out)
		}
	}
	if _, err := os.Stat(filepath.Join(mirrorsDir(b.m), "it")); !os.IsNotExist(err) {
		t.Fatalf("a request queued across Forget made a mirror again: %v", err)
	}
}

// Reviews 9, 10 and 11: the report's own lines, its unpack line and its
// status lines, decide which outcome can be, before go-git's reading is
// looked at. Each reply below answers a push of agent/t in place of the
// remote, with its outcome. On round 9 "ok" then "ng refused" was
// rejected, since go-git's error was looked at first (upstream.go:263);
// on round 10 an unpack failure with no status line was unknown, though
// git's receive-pack moves no ref when the unpack fails (upstream.go:268);
// on round 11 "unpack " with no reason was rejected, and an unpack failure
// with "ng <ref> unpacker error", what git sends, unknown (report.go now).
func TestReportLinesDecideTheOutcome(t *testing.T) {
	u := newUpstream(t)
	u.repo(t)
	b := newBox(t, u)
	dir := t.TempDir()
	clone := filepath.Join(dir, "c")
	run(t, dir, "clone", "-q", b.url(), clone)
	run(t, clone, "checkout", "-q", "-b", "agent/t")
	const ref = "refs/heads/agent/t"
	ok, unpack := pktLine("unpack ok\n"), pktLine("unpack index-pack abnormal exit\n")
	// "ok alone" last: git then holds origin/agent/t, which the mirror,
	// following the remote, does not.
	for i, c := range []struct {
		name, reply, push, why string
	}{
		{"ok then ng refused", ok + pktLine("ok "+ref+"\n") + pktLine("ng "+ref+" refused\n"), PushUnknown, whyContradicts},
		{"ng refused then ok", ok + pktLine("ng "+ref+" refused\n") + pktLine("ok "+ref+"\n"), PushUnknown, whyContradicts},
		{"ok then ng ok", ok + pktLine("ok "+ref+"\n") + pktLine("ng "+ref+" ok\n"), PushUnknown, whyUnknown},
		{"ok twice", ok + pktLine("ok "+ref+"\n") + pktLine("ok "+ref+"\n"), PushUnknown, whyContradicts},
		{"ok and another ref", ok + pktLine("ok "+ref+"\n") + pktLine("ok refs/heads/agent/other\n"), PushUnknown, whyContradicts},
		{"ok and an ng of another", ok + pktLine("ok "+ref+"\n") + pktLine("ng refs/heads/agent/other ok\n"), PushUnknown, whyUnknown},
		{"another ref alone", ok + pktLine("ok refs/heads/agent/other\n"), PushUnknown, whyContradicts},
		{"ng ok alone", ok + pktLine("ng "+ref+" ok\n"), PushUnknown, whyUnknown},
		{"ng refused alone", ok + pktLine("ng "+ref+" refused\n"), PushRejected, whyRejected},
		{"unpack failed, no status line", unpack, PushRejected, whyRejected},
		{"unpack failed, then ok", unpack + pktLine("ok "+ref+"\n"), PushUnknown, whyContradicts},
		{"no unpack line, ok", pktLine("ok " + ref + "\n"), PushUnknown, whyUnknown},
		{"unpack failed, then ng unpacker error", unpack + pktLine("ng "+ref+" unpacker error\n"), PushRejected, whyRejected},
		{"bare unpack", pktLine("unpack\n"), PushUnknown, whyUnknown},
		{"unpack with no reason", pktLine("unpack \n"), PushUnknown, whyUnknown},
		{"ok alone", ok + pktLine("ok "+ref+"\n"), PushAccepted, ""},
	} {
		u.mu.Lock()
		u.answer = func(w http.ResponseWriter) bool {
			w.Header().Set("Content-Type", "application/x-git-receive-pack-result")
			io.WriteString(w, c.reply+"0000")
			return true
		}
		u.mu.Unlock()
		commit(t, clone, "t"+strconv.Itoa(i), c.name)
		out, pushed := try(t, clone, "push", "origin", "agent/t")
		if pushed != (c.why == "") || !strings.Contains(out, c.why) {
			t.Errorf("%s: the box: %v %s", c.name, pushed, out)
		}
		if got := b.last(); got.Push != c.push || got.Why != c.why {
			t.Errorf("%s: recorded as %+v, want %s", c.name, got, c.push)
		}
	}
}

// Review 12, P2 1: a reply is complete only if its read ends cleanly. The
// remote answers a well-formed refusal, then breaks the connection before
// its body ends. go-git decodes the refusal from the first bytes; the
// push is unknown, not rejected, since the whole reply never came. On
// round 12 the read error was dropped and it was recorded rejected
// (upstream.go:149).
func TestRefusalWithABrokenReplyIsUnknown(t *testing.T) {
	u := newUpstream(t)
	u.repo(t)
	b := newBox(t, u)
	dir := t.TempDir()
	clone := filepath.Join(dir, "c")
	run(t, dir, "clone", "-q", b.url(), clone)
	run(t, clone, "checkout", "-q", "-b", "agent/k")
	commit(t, clone, "k.txt", "broken reply\n")
	const ref = "refs/heads/agent/k"
	u.mu.Lock()
	u.answer = func(w http.ResponseWriter) bool {
		w.Header().Set("Content-Type", "application/x-git-receive-pack-result")
		io.WriteString(w, pktLine("unpack ok\n")+pktLine("ng "+ref+" refused\n")+"0000")
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler) // the body never ends
	}
	u.mu.Unlock()
	out, ok := try(t, clone, "push", "origin", "agent/k")
	if ok || !strings.Contains(out, whyUnknown) {
		t.Fatalf("the box: %v %s", ok, out)
	}
	if got := b.last(); got.Push != PushUnknown || got.Why != whyUnknown {
		t.Fatalf("recorded as %+v", got)
	}
}
