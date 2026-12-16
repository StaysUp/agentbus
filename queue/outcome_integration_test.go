//go:build integration

package queue

import (
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/testwait"
)

// Codex's P1 on the first round (2026-11-24): the finisher writes a job's
// outcome into the record and then ends the job, and a planning read between
// the two saw the record's new applied mark with the job not yet finished, so
// an apply of a covered turn made a second job. Outcome makes the two one step
// for every planning read: a read waits until the job has ended.
func TestOutcomeIsOneStepForPlanning(t *testing.T) {
	q, _ := open(t)
	rn := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Connector: conA})
	first := makeJob(t, q, Spec{Harness: "claude", FolderRef: refX, Machine: conA, Isolate: true})
	ws := ids.WorkspaceID(first.Session)
	runJob(t, q, rn, Result{Changeset: hexOf('1'), Checkpoint: "cp1"})

	inside, release, read := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		_ = q.Outcome(func() error {
			close(inside)
			<-release
			return nil
		})
	}()
	<-inside
	// Every planning read takes the lock the outcome holds, so none runs
	// while the outcome is written: read off the lock, not off a pause.
	if q.applyMu.TryLock() {
		q.applyMu.Unlock()
		t.Fatal("a planning read can run while an outcome is being written")
	}
	// The read says whether it returned before the outcome was let go. A
	// read that took no lock returns at once, so the test yields to it (a
	// count of yields, not a span of time) before it lets go. A right read
	// can only wait: a slow machine can hide a read that took no lock,
	// never fail a right one. Removing the read's lock fails it 20 in 20.
	var let atomic.Bool
	early := make(chan bool, 1)
	go func() {
		_, _, _, _ = q.AppliableCursor(DefaultTeam, ws)
		early <- !let.Load()
		close(read)
	}()
	for i := 0; i < 200000 && len(early) == 0; i++ {
		runtime.Gosched()
	}
	let.Store(true)
	close(release)
	testwait.Recv(t, "the planning read once the outcome was written", read)
	if <-early {
		t.Fatal("a planning read ran while an outcome was being written")
	}
}
