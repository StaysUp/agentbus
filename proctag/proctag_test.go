package proctag

import (
	"slices"
	"testing"
	"time"
)

func TestEnvAndFrom(t *testing.T) {
	if got := Env("t_1", "ws_1"); !slices.Equal(got, []string{"AGENTBUS_TURN=t_1", "AGENTBUS_WORKSPACE=ws_1"}) {
		t.Fatalf("Env = %q", got)
	}
	if got := Env("c_1", ""); !slices.Equal(got, []string{"AGENTBUS_TURN=c_1"}) {
		t.Fatalf("Env with no workspace = %q", got)
	}
	env := []string{"PATH=/bin", "AGENTBUS_TURN=t_1", "AGENTBUS_TURNX=no", "AGENTBUS_WORKSPACE=ws_1", "HOME=/h"}
	if got := From(env); !slices.Equal(got, []string{"AGENTBUS_TURN=t_1", "AGENTBUS_WORKSPACE=ws_1"}) {
		t.Fatalf("From = %q", got)
	}
	if turn, ws := tagOf(env); turn != "t_1" || ws != "ws_1" {
		t.Fatalf("tagOf = %q %q", turn, ws)
	}
}

// Stop signals only what match picks, and nothing when the processes
// cannot be read. Signals go to pids no process has (a stand-in list), so
// the test signals nothing real.
func TestStopPicksAndReadsAgain(t *testing.T) {
	defer func(f func() ([]Proc, error)) { lister = f }(lister)
	lister = func() ([]Proc, error) { return nil, ErrUnsupported }
	if n := Stop(func(Proc) bool { return true }, time.Millisecond); n != 0 {
		t.Fatalf("Stop with no list signalled %d", n)
	}
	reads := 0
	lister = func() ([]Proc, error) {
		reads++
		if reads > 1 {
			// The picked process is gone and another took a pid: nothing
			// is left to wait for or kill.
			return []Proc{{PID: noPID + 1, Start: 9, Turn: "t_a"}}, nil
		}
		return []Proc{{PID: noPID, Start: 1, Turn: "t_a"}, {PID: noPID + 1, Start: 2, Turn: "t_b"}}, nil
	}
	if n := Stop(func(p Proc) bool { return p.Turn == "t_a" }, time.Hour); n != 1 {
		t.Fatalf("Stop signalled %d, want 1", n)
	}
	if reads != 2 {
		t.Fatalf("Stop read the list %d times, want 2: once to pick, once to see it gone", reads)
	}
}

// noPID is above every pid limit (macOS 99998, Linux 4194304), so no
// process has it.
const noPID = 1 << 30

// A runner inside a turn passes that turn on, after whatever it was within,
// and a process of the inner turn belongs to every outer one.
func TestNestedAndOf(t *testing.T) {
	if got := Nested([]string{"PATH=/bin"}); got != nil {
		t.Fatalf("Nested with no tag = %q, want none", got)
	}
	if got := Nested([]string{"AGENTBUS_TURN=t_b", "AGENTBUS_WITHIN=t_a"}); !slices.Equal(got, []string{"AGENTBUS_WITHIN=t_a,t_b"}) {
		t.Fatalf("Nested = %q", got)
	}
	env := []string{"AGENTBUS_TURN=t_c", "AGENTBUS_WITHIN=t_a,t_b"}
	if got := From(env); !slices.Equal(got, env) {
		t.Fatalf("From = %q, want the Within entry too", got)
	}
	p := Proc{Turn: "t_c", Within: withinOf(env)}
	for _, turn := range []string{"t_a", "t_b", "t_c"} {
		if !p.Of(turn) {
			t.Errorf("a process of t_c within t_a,t_b is not %s's", turn)
		}
	}
	if p.Of("t_d") || p.Of("") {
		t.Error("a process is taken for a turn it is not in")
	}
}
