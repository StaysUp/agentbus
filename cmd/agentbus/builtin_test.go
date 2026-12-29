package main

import (
	"strings"
	"testing"

	"github.com/staysup/agentbus/queue"
)

// A stop always says one line that the service stopped, also with no turn
// running (#482: up stopped with none said nothing). With turns left running
// in up's built-in runner, the same line names the count and the way to stop
// them.
func TestStoppedLine(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		mode string
		n    int
		want string
	}{
		{modeUp, -1, "agentbus up stopped"},
		{modeUp, 0, "agentbus up stopped"},
		{modeServer, 0, "agentbus server stopped"},
		{modeRunner, 0, "agentbus runner stopped"},
		{modeUp, 1, "agentbus up stopped. 1 turn is still running: stopping agentbus up does not stop it. Start agentbus up again to watch or stop it"},
		{modeUp, 3, "agentbus up stopped. 3 turns are still running: stopping agentbus up does not stop them. Start agentbus up again to watch or stop them"},
	} {
		got := stoppedLine(c.mode, c.n)
		if got != c.want {
			t.Errorf("stoppedLine(%q, %d) = %q, want %q", c.mode, c.n, got, c.want)
		}
		if strings.Contains(got, "\n") {
			t.Errorf("stoppedLine(%q, %d) is more than one line", c.mode, c.n)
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
