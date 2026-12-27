package runner

// Round 8 of the disk work: use stamps have one owner and one key (the
// copy's CopyKey). Agy's cases on round 7.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/queue"
)

// A hook or legacy turn names no workspace: its copy is keyed by its
// session, and its end stamps it there. Round 7 keyed stamps by the spec's
// workspace only, so such a copy had none.
func TestHookTurnStampsItsCopy(t *testing.T) {
	r, root := storageRunner(t)
	const sess = "s_0123456789abcdef"
	copyAt(t, filepath.Join(root, "work", "copies"), sess, time.Now().Add(-48*time.Hour))
	j := queue.Job{ID: "job_0123456789abcdef", Kind: queue.KindTurn, Session: sess}
	before := time.Now().Add(-time.Second)
	runHeld(t, r, j)
	fi, err := os.Lstat(r.usedPath(keyOf(t, sess)))
	if err != nil {
		t.Fatalf("the hook turn's copy has no record of use: %v", err)
	}
	if fi.ModTime().Before(before) {
		t.Errorf("the record of use reads %s, want now", fi.ModTime())
	}
}

// A marker of a job cut off in a copy that is gone since: no stamp is made
// for it, and the marker goes.
func TestSettleStampsOnlyACopyThatExists(t *testing.T) {
	r, _ := storageRunner(t)
	const ws = "ws_0123456789abcdef" // no copy of it
	j := queue.Job{ID: "job_0123456789abcdef", Spec: queue.Spec{Workspace: ws}}
	r.beginJob(j, touchOf(j))
	r.settleInterrupted()
	if _, err := os.Lstat(r.usedPath(keyOf(t, ws))); !os.IsNotExist(err) {
		t.Errorf("a stamp of a copy that is gone: %v, want none", err)
	}
	if left, _ := filepath.Glob(r.usedPath(keyOf(t, ws)) + runningSep + "*"); len(left) != 0 {
		t.Errorf("markers left: %q, want none", left)
	}
}

// A marker stays when its copy's stamp cannot be written, for the next
// start to settle.
func TestSettleKeepsAMarkerItCouldNotStamp(t *testing.T) {
	r, root := storageRunner(t)
	const ws = "ws_0123456789abcdef"
	copyAt(t, filepath.Join(root, "work", "copies"), ws, time.Now())
	j := queue.Job{ID: "job_0123456789abcdef", Spec: queue.Spec{Workspace: ws}}
	r.beginJob(j, touchOf(j))
	// The stamp's name is taken by a folder: it cannot be written.
	if err := os.MkdirAll(filepath.Join(r.usedPath(keyOf(t, ws)), "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	r.settleInterrupted()
	if left, _ := filepath.Glob(r.usedPath(keyOf(t, ws)) + runningSep + "*"); len(left) != 1 {
		t.Errorf("markers left: %q, want the one whose stamp failed", left)
	}
}

// Two jobs cut off in one copy count once.
func TestSettleCountsEachCopyOnce(t *testing.T) {
	r, root := storageRunner(t)
	const ws = "ws_0123456789abcdef"
	copyAt(t, filepath.Join(root, "work", "copies"), ws, time.Now())
	for _, id := range []string{"job_0123456789abcdef", "job_fedcba9876543210"} {
		j := queue.Job{ID: id, Spec: queue.Spec{Workspace: ws}}
		r.beginJob(j, touchOf(j))
	}
	var mu sync.Mutex
	n := 0
	r.cfg.Logf = func(f string, a ...any) {
		if strings.Contains(fmt.Sprintf(f, a...), "interrupted=true") {
			mu.Lock()
			n++
			mu.Unlock()
		}
	}
	r.settleInterrupted()
	if n != 1 {
		t.Errorf("counted the copy %d times, want once", n)
	}
}
