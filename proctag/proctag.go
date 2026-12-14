// Package proctag marks the processes of a turn and finds them again. The
// runner sets two variables in the environment of every turn and every
// command it runs: Turn, the turn's id (a command's c_ id), and Workspace,
// the workspace's id. A process keeps its environment across fork, exec,
// setsid and the loss of its parent, so a process that left its turn's
// process tree still carries them. List reads them back from the kernel,
// for processes of this user only: sysctl KERN_PROCARGS2 on macOS (what
// ps -E reads), /proc/<pid>/environ on Linux. GitHub Actions' runner does
// the same with RUNNER_TRACKING_ID (actions/runner, JobExtension.cs).
//
// A turn can start AgentBus itself, such as a scratch agentbus up a builder
// tests with. That runner's own turns and commands carry its turns' tags, and
// a third variable, Within, names the turns it runs inside: the tag of the
// runner's own environment, and whatever that was within. So the outer
// turn's end stops them too, after the inner runner that would have stopped
// them is gone.
//
// A process that clears or replaces its own environment is not found here;
// the runner's process tree (run/proctree.go) still catches most of those.
// The environment read is the one the process was started with: a variable
// it sets or unsets later is not seen, on either system.
//
// It imports nothing of the module, so every package may use it.
package proctag

import (
	"errors"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"
)

// The two variables. The runner strips every AGENTBUS_ variable it inherited
// before it sets them, so a turn carries its own, never its runner's. Within
// carries its runner's, when the runner runs inside a turn (Nested).
const (
	Turn      = "AGENTBUS_TURN"
	Workspace = "AGENTBUS_WORKSPACE"
	Within    = "AGENTBUS_WITHIN"
)

// Proc is one tagged process.
type Proc struct {
	PID int
	// Start is when it started, in the system's own unit. It is only
	// compared with another reading of the same pid, so a reused pid is not
	// taken for the process that had it.
	Start           int64
	Turn, Workspace string
	// Within is the turns its turn runs inside, outermost first: the turn of
	// the AgentBus that started its turn, when that ran inside a turn too.
	Within []string
	// Args is the command line it runs (argv), read with its tag: on macOS
	// from the same read, on Linux between two reads of its start time
	// that agree.
	Args []string
	// Started is when it started, on this machine's clock.
	Started time.Time
}

// ErrUnsupported: this system's processes cannot be read.
var ErrUnsupported = errors.New("proctag: processes cannot be read on this system")

// Env is the two variables as environment entries, for a turn or command of
// turn in workspace. An empty value is left out.
func Env(turn, workspace string) []string {
	var out []string
	if turn != "" {
		out = append(out, Turn+"="+turn)
	}
	if workspace != "" {
		out = append(out, Workspace+"="+workspace)
	}
	return out
}

// From is the tag entries env carries. A helper that builds a clean
// environment for a child adds them, so the child stays in its turn.
func From(env []string) []string {
	var out []string
	for _, kv := range env {
		if strings.HasPrefix(kv, Turn+"=") || strings.HasPrefix(kv, Workspace+"=") || strings.HasPrefix(kv, Within+"=") {
			out = append(out, kv)
		}
	}
	return out
}

// Nested is the Within entry for a turn or command a runner starts whose own
// environment is runner: the turns the runner itself runs inside, its own
// Within and then its own Turn. None when the runner carries no tag.
func Nested(runner []string) []string {
	turn, _ := tagOf(runner)
	within := withinOf(runner)
	if turn != "" {
		within = append(within, turn)
	}
	if len(within) == 0 {
		return nil
	}
	return []string{Within + "=" + strings.Join(within, ",")}
}

// Of says whether p belongs to turn: its own tag, or a turn it runs inside.
func (p Proc) Of(turn string) bool {
	return turn != "" && (p.Turn == turn || slices.Contains(p.Within, turn))
}

// withinOf reads Within out of an environment.
func withinOf(env []string) []string {
	var out []string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, Within+"="); ok {
			out = out[:0]
			for _, t := range strings.Split(v, ",") {
				if t != "" {
					out = append(out, t)
				}
			}
		}
	}
	return out
}

// List is every running process of this user that carries a tag, but the
// caller itself. A process that cannot be read (it ended since the listing,
// or it is not this user's) is left out.
func List() ([]Proc, error) {
	ps, err := list()
	if err != nil {
		return nil, err
	}
	self := os.Getpid()
	out := ps[:0]
	for _, p := range ps {
		if p.PID != self && p.PID > 1 {
			out = append(out, p)
		}
	}
	return out, nil
}

// tagOf reads the two variables out of an environment.
func tagOf(env []string) (turn, workspace string) {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, Turn+"="); ok {
			turn = v
		} else if v, ok := strings.CutPrefix(kv, Workspace+"="); ok {
			workspace = v
		}
	}
	return turn, workspace
}

// poll is how often Stop reads the processes again while it waits.
const poll = 50 * time.Millisecond

// lister is List, or a stand-in in tests.
var lister = List

// Stop stops every tagged process match picks: SIGTERM, then SIGKILL to each
// still running after grace. A process is signalled only while its pid,
// start time and tag still read as picked, so a pid another process took in
// the meantime is never signalled. It returns how many processes got
// SIGTERM. When processes cannot be read, it stops nothing.
func Stop(match func(Proc) bool, grace time.Duration) int {
	picked := func() map[int]int64 {
		ps, err := lister()
		if err != nil {
			return nil
		}
		m := map[int]int64{}
		for _, p := range ps {
			if match(p) {
				m[p.PID] = p.Start
			}
		}
		return m
	}
	first := picked()
	if len(first) == 0 {
		return 0
	}
	for pid := range first {
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
	// still is what of first is still running, read again.
	still := func() map[int]int64 {
		now := picked()
		for pid, start := range now {
			if s, ok := first[pid]; !ok || s != start {
				delete(now, pid)
			}
		}
		return now
	}
	left := still()
	for deadline := time.Now().Add(grace); len(left) > 0 && time.Now().Before(deadline); left = still() {
		time.Sleep(poll)
	}
	for pid := range left {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	return len(first)
}
