package main

import (
	"testing"

	"github.com/staysup/agentbus/queue"
)

// What up says of the turns its stop leaves running: nothing for none, and a
// line that names the count and the way to stop them.
func TestStillRunning(t *testing.T) {
	t.Parallel()
	for n, want := range map[int]string{
		-1: "",
		0:  "",
		1:  "1 turn is still running: stopping agentbus up does not stop it. Start agentbus up again to watch or stop it",
		3:  "3 turns are still running: stopping agentbus up does not stop them. Start agentbus up again to watch or stop them",
	} {
		if got := stillRunning(n); got != want {
			t.Errorf("stillRunning(%d) = %q, want %q", n, got, want)
		}
	}
}

// A job a runner holds is running. One still queued is not, and neither is
// one that ended between the two reads of the queue's list.
func TestRunningOf(t *testing.T) {
	t.Parallel()
	jobs := []queue.Job{
		{State: queue.Queued}, {State: queue.Taken}, {State: queue.Running},
		{State: queue.Finished}, {State: queue.Failed}, {State: queue.Cancelled},
	}
	if n := runningOf(jobs); n != 2 {
		t.Fatalf("runningOf = %d, want 2", n)
	}
}
