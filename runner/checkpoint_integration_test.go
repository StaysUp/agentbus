//go:build integration

package runner

import (
	"testing"
	"time"

	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/queue"
)

// A checkpoint control asks for is taken off the heartbeat loop: while one is
// held up, the attempt's heartbeats go on, so a cancel is still heard and the
// lease is still renewed (review P2, 2026-11-28: taken inside the loop, a
// checkpoint past the lease lost a healthy turn, and a stop waited for it).
func TestSlowCheckpointHoldsNoHeartbeat(t *testing.T) {
	began, hold := make(chan struct{}, 1), make(chan struct{})
	freeze = func(s *isolation.Space, name string) (string, error) {
		select {
		case began <- struct{}{}:
		default:
		}
		<-hold
		// Released only as the test ends, once the turn has ended: its copy
		// may be gone, so it is not read.
		return name, nil
	}
	t.Cleanup(func() { freeze = isolation.Freeze })
	w := newWorld(t, 1)
	t.Cleanup(func() { close(hold) })
	j := w.create(t, queue.Spec{Harness: "claude", Folder: t.TempDir(), Isolate: true, Prompt: "hold"})
	waitFor(t, "the turn", func() bool { return len(w.runs()) == 1 })
	if _, err := w.q.AskCheckpoint(queue.DefaultTeam, j.Turn); err != nil {
		t.Fatal(err)
	}
	select {
	case <-began:
	case <-time.After(10 * time.Second):
		t.Fatal("the runner never took the checkpoint asked for")
	}
	// The checkpoint is held; a cancel still reaches the turn.
	if _, err := w.q.Cancel(queue.DefaultTeam, j.ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the cancelled job to end while its checkpoint is held", func() bool { return w.job(t, j.ID).Ended != nil })
	if got := w.job(t, j.ID); got.State != queue.Cancelled {
		t.Fatalf("the job ended %s %s, want cancelled", got.State, got.Reason)
	}
}
