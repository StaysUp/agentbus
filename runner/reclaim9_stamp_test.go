package runner

// Round 9 of the disk work: a closed copy's record of use goes with what
// removes the copy, under its lock; and the P3s. Agy's cases on round 8.

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/testwait"
)

// A close waits behind a turn. The turn lets go of its copy, and the close
// runs and removes it, before the turn's end writes its record of use (the
// order round 8 had). The turn's end no longer holds the copy, so it writes
// none: the close never leaves a stamp behind it.
func TestCloseBehindATurnLeavesNoStamp(t *testing.T) {
	const ws = "ws_0123456789abcdef"
	r, _ := closeRig(t, ws, ws)
	key := keyOf(t, ws)
	turn := queue.Job{ID: "job_7a7a7a7a7a7a7a7a", Kind: queue.KindTurn, Session: "s_0123456789abcdef",
		Spec: queue.Spec{Workspace: ids.WorkspaceID(ws)}, Workspace: &queue.Workspace{Space: ws}}
	turnAt := &attempt{r: r, job: turn, cancel: make(chan struct{}), stale: make(chan struct{})}
	tt := touchOf(turn)
	r.beginJob(turn, tt)
	turnRelease, _ := r.holdCopy(context.Background(), turnAt)

	closed := make(chan struct{})
	go func() {
		defer close(closed)
		runClose(t, r, closeJob(ws, ws))
	}()
	testwait.Until(t, "the close waits behind the turn", func() bool {
		r.copiesMu.Lock()
		defer r.copiesMu.Unlock()
		return len(r.copies[key]) == 2
	})
	turnRelease()
	testwait.Recv(t, "the close ends", closed)
	r.endJob(turn, turnAt.copyHeld, tt) // the turn's end, after the close
	if _, err := os.Lstat(r.usedPath(key)); !os.IsNotExist(err) {
		t.Errorf("a record of use of the closed copy: %v, want none", err)
	}
}

// A marker of a job cut off in a copy that is gone since: its record of use
// goes with the markers.
func TestSettleForgetsAGoneCopy(t *testing.T) {
	r, _ := storageRunner(t)
	const ws = "ws_0123456789abcdef" // no copy of it
	r.markUsed(keyOf(t, ws), time.Now())
	j := queue.Job{ID: "job_0123456789abcdef", Spec: queue.Spec{Workspace: ws}}
	r.beginJob(j, touchOf(j))
	r.settleInterrupted()
	if _, err := os.Lstat(r.usedPath(keyOf(t, ws))); !os.IsNotExist(err) {
		t.Errorf("the record of use of a gone copy: %v, want none", err)
	}
}

// A close control handed out (the retired clean) removes the copy's record
// of use with the copy.
func TestRetiredCleanForgetsTheCopy(t *testing.T) {
	r, _ := storageRunner(t)
	storageControl(t, r)
	const sess = "s_0123456789abcdef"
	r.markUsed(keyOf(t, sess), time.Now())
	r.clean(context.Background(), queue.Workspace{Session: sess, Kind: queue.WorkspaceCopy, Space: sess})
	if _, err := os.Lstat(r.usedPath(keyOf(t, sess))); !os.IsNotExist(err) {
		t.Errorf("the record of use after the clean: %v, want none", err)
	}
}

// The funnel marks a log or the blob cache for the walk before any job
// ended: a job's end after it does not find a map it cannot write.
func TestJobEndAfterAFunnelMark(t *testing.T) {
	r, _ := storageRunner(t)
	r.meter.mu.Lock()
	r.meter.markDirty(stateName)
	r.meter.mu.Unlock()
	r.meter.jobEnded(copyTouch(t, "ws_0123456789abcdef"))
}

// A job's end writes its copy's record of use only while it holds the copy:
// once it let go, a close may run, so it writes none. Run as runAttempt
// does, its end writes one.
func TestEndJobStampsOnlyUnderItsLock(t *testing.T) {
	const ws = "ws_0123456789abcdef"
	r, _ := closeRig(t, ws, ws)
	key := keyOf(t, ws)
	r.forgetUsed(key)
	turn := queue.Job{ID: "job_7a7a7a7a7a7a7a7a", Kind: queue.KindTurn, Session: "s_0123456789abcdef",
		Spec: queue.Spec{Workspace: ids.WorkspaceID(ws)}, Workspace: &queue.Workspace{Space: ws}}
	at := &attempt{r: r, job: turn, cancel: make(chan struct{}), stale: make(chan struct{})}
	tt := touchOf(turn)
	r.beginJob(turn, tt)
	release, _ := r.holdCopy(context.Background(), at)
	release()
	r.endJob(turn, at.copyHeld, tt)
	if _, err := os.Lstat(r.usedPath(key)); !os.IsNotExist(err) {
		t.Fatalf("a record of use written after the job let go: %v, want none", err)
	}
	runHeld(t, r, turn)
	if _, err := os.Lstat(r.usedPath(key)); err != nil {
		t.Errorf("a record of use written while the job held its copy: %v, want one", err)
	}
}
