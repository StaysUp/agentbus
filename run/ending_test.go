package run

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// Only ending signals the processes of a running turn or command, so each
// way one ends has the one deadline. The rest of the package calls its begin
// and finish. A saved tree (treefile.go) belongs to a turn that ended.
func TestOnlyEndingEndsATree(t *testing.T) {
	calls := regexp.MustCompile(`\btree\.(signal|kill|end|endBy)\(|\bproctag\.Stop\(`)
	may := []string{"ending.go", "tagsweep.go", "treefile.go"}
	// A pid alone may name another process by now. The tree signals its own,
	// read again right before; any other goes through proctag.Proc.Signal.
	bare := regexp.MustCompile(`\b(syscall|unix)\.(Kill|Tgkill|PidfdSendSignal)\(|\.Process\.(Kill|Signal)\(`)
	ents, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, ent := range ents {
		name := ent.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			if bare.MatchString(line) && name != "proctree.go" {
				t.Errorf("%s:%d signals a bare pid: use proctag.Proc.Signal: %s", name, i+1, strings.TrimSpace(line))
			}
			if !calls.MatchString(line) {
				continue
			}
			seen++
			if !slices.Contains(may, name) {
				t.Errorf("%s:%d ends processes itself, so with a deadline of its own: go through ending (begin, finish): %s", name, i+1, strings.TrimSpace(line))
			}
		}
	}
	if seen == 0 {
		t.Error("the check found no call at all: it no longer reads what it should")
	}
}

// A process that took a member's pid is not the member: a tagged one is then
// the tag's to signal. The child's pid is its own until it is reaped.
func TestProcTreeHasByStart(t *testing.T) {
	tr := &procTree{root: 100, rootStart: 50, members: map[int]int64{101: 51}}
	for _, c := range []struct {
		pid   int
		start int64
		want  bool
	}{{101, 51, true}, {101, 60, false}, {102, 51, false}, {100, 50, true}} {
		if got := tr.has(c.pid, c.start); got != c.want {
			t.Errorf("has(%d, %d) = %t, want %t", c.pid, c.start, got, c.want)
		}
	}
	tr.rootGone = true
	if tr.has(100, 50) {
		t.Error("the tree has its child after it was reaped")
	}
}

// A SIGKILL is told of the members that still run, not of one that has
// ended and is not reaped, and the tree is not locked while it is told: its
// poll does not wait on the log. The pids are past any a system gives.
func TestProcTreeKillTellsWhatRuns(t *testing.T) {
	const base = 1 << 30
	tr := &procTree{root: base, rootStart: 50, rootGone: true, members: map[int]int64{base + 1: 51, base + 2: 52},
		read: func(int64) ([]proc, error) {
			return []proc{{pid: base + 1, ppid: 1, sid: base + 1, start: 51, ended: true}, {pid: base + 2, ppid: 1, sid: base + 2, start: 52}}, nil
		}}
	var told []int
	tr.kill(graceEnds(0), func(_ time.Time, pids []int) {
		told = pids
		if !tr.mu.TryLock() {
			t.Error("the tree is locked while its SIGKILL is told")
			return
		}
		tr.mu.Unlock()
	})
	if !same(told, []int{base + 2}) {
		t.Fatalf("told %v, want only %d, which runs", told, base+2)
	}
}
