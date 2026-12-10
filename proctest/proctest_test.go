//go:build darwin || linux

package proctest

import (
	"os"
	"testing"
)

// This test's own process is running; a pid no process can have is gone.
func TestOfSelfAndNone(t *testing.T) {
	if s := Of(os.Getpid()); s != Running {
		t.Errorf("this process reads %s, want running", s)
	}
	if !Alive(os.Getpid()) {
		t.Error("this process reads as not alive")
	}
	for _, pid := range []int{0, -1, 1 << 30} {
		if s := Of(pid); s != Gone {
			t.Errorf("pid %d reads %s, want gone", pid, s)
		}
	}
}
