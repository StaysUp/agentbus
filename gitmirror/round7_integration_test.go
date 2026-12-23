//go:build integration

package gitmirror

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// P2 (review 7): every write to a mirror holds the integration's lock and
// checks the generation its request started with. A refresh of an
// existing mirror fetches, then the integration is forgotten before the
// refresh writes HEAD: the HEAD write never happens, no path of the
// mirror is made again, and the box is told why. On round 7 the refresh
// wrote HEAD after Forget, and go-billy made it/o/r.git again for it
// (upstream.go:85).
func TestForgetBetweenARefreshsFetchAndItsHeadLeavesNoPath(t *testing.T) {
	u := newUpstream(t)
	u.repo(t)
	b := newBox(t, u)
	dir := t.TempDir()
	clone := filepath.Join(dir, "c")
	run(t, dir, "clone", "-q", b.url(), clone)
	var once sync.Once
	b.m.mu.Lock()
	b.m.testBeforeHead = func() {
		once.Do(func() {
			if err := b.m.Forget("it"); err != nil {
				t.Error(err)
			}
		})
	}
	b.m.mu.Unlock()
	out, ok := try(t, clone, "fetch", "-q")
	if ok || !strings.Contains(out, whyGone) {
		t.Fatalf("the fetch: %v %s", ok, out)
	}
	if _, err := os.Stat(filepath.Join(mirrorsDir(b.m), "it")); !os.IsNotExist(err) {
		t.Fatalf("a write after Forget made a path of the mirror again: %v", err)
	}
}

// P2 (review 7): a push whose client asks for neither report-status nor
// side-band gets an empty reply, and its known outcome stays: the remote
// takes it, the box gets 200, and the record says accepted, with its
// update. On round 7 the empty reply turned it into a 400 and an outcome
// with no push and no update (gitmirror.go:327).
func TestPushWithNoReportKeepsItsOutcome(t *testing.T) {
	u := newUpstream(t)
	u.repo(t)
	b := newBox(t, u)
	dir := t.TempDir()
	clone := filepath.Join(dir, "c")
	run(t, dir, "clone", "-q", b.url(), clone)
	run(t, clone, "checkout", "-q", "-b", "agent/v")
	id := commit(t, clone, "v.txt", "no report\n")
	list := gitIn(t, clone, nil, "rev-list", "--objects", "origin/main.."+id)
	pack := gitIn(t, clone, list, "pack-objects", "--stdout", "-q")
	// Capabilities with neither report-status nor side-band.
	body := pktLine(strings.Repeat("0", 40)+" "+id+" refs/heads/agent/v\x00ofs-delta\n") + "0000" + string(pack)
	resp, err := http.Post(b.url()+"/git-receive-pack", "application/x-git-receive-pack-request", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	reply, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	got := b.last()
	if resp.StatusCode != http.StatusOK || got.Status != http.StatusOK || got.Push != PushAccepted || got.Why != "" ||
		got.Update == nil || got.Update.New != id || !got.Decided {
		t.Fatalf("the box got %d %q; recorded as %+v", resp.StatusCode, reply, got)
	}
	if at := u.ref(t, "refs/heads/agent/v"); at != id {
		t.Fatalf("the remote's agent/v is %q", at)
	}
}
