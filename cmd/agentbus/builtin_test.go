package main

import "testing"

// What up says of the turns its stop leaves running: nothing for none, and a
// line that names the count and the way to stop them.
func TestStillRunning(t *testing.T) {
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
