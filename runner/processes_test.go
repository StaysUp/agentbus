package runner

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/proctag"
	"github.com/staysup/agentbus/queue"
)

// A turn's processes are those carrying its tag, oldest first, each with
// its command line and how long it has run; another turn's, or a
// workspace's alone, are not.
func TestTurnProcessesAreTheTurnsOnly(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	ps := []proctag.Proc{
		{PID: 30, Turn: "t_1111111111111111", Args: []string{"node", "server.js"}, Started: now.Add(-5 * time.Second)},
		{PID: 20, Turn: "t_1111111111111111", Args: []string{"claude", "-p"}, Started: now.Add(-90 * time.Second)},
		{PID: 40, Turn: "t_2222222222222222", Args: []string{"other"}, Started: now.Add(-time.Second)},
		{PID: 50, Workspace: "ws_1111111111111111", Args: []string{"copy"}, Started: now.Add(-time.Second)},
	}
	got := TurnProcesses(ps, "t_1111111111111111", now)
	if got.More || len(got.Processes) != 2 {
		t.Fatalf("TurnProcesses = %+v, want the turn's two", got)
	}
	first, second := got.Processes[0], got.Processes[1]
	if first.PID != 20 || first.Command != "claude -p" || first.Seconds != 90 || !first.Started.Equal(now.Add(-90*time.Second)) {
		t.Errorf("first = %+v, want pid 20, claude -p, 90 seconds", first)
	}
	if second.PID != 30 || second.Command != "node server.js" || second.Seconds != 5 {
		t.Errorf("second = %+v, want pid 30, node server.js, 5 seconds", second)
	}
	if none := TurnProcesses(ps, "t_3333333333333333", now); none.Processes == nil || len(none.Processes) != 0 {
		t.Errorf("a turn with none = %+v, want an empty list", none)
	}
}

// A long command line is cut on a character's start and marked; past the
// count or the bytes of one answer, the rest are left out and More says so.
func TestTurnProcessesFitOneAnswer(t *testing.T) {
	now := time.Now()
	long := strings.Repeat("é", queue.MaxCommandBytes) // 2 bytes each
	got := TurnProcesses([]proctag.Proc{{PID: 2, Turn: "t_1", Args: []string{long}, Started: now}}, "t_1", now)
	c := got.Processes[0]
	if !c.CommandCut || len(c.Command) > queue.MaxCommandBytes || !strings.HasPrefix(long, c.Command) {
		t.Errorf("a long command: cut %v, %d bytes, want cut at most %d on a character", c.CommandCut, len(c.Command), queue.MaxCommandBytes)
	}
	var many []proctag.Proc
	for i := range queue.MaxProcesses + 1 {
		many = append(many, proctag.Proc{PID: 10 + i, Turn: "t_1", Args: []string{"x"}, Started: now})
	}
	if got := TurnProcesses(many, "t_1", now); !got.More || len(got.Processes) != queue.MaxProcesses {
		t.Errorf("%d processes: %d listed, more %v; want %d and more", len(many), len(got.Processes), got.More, queue.MaxProcesses)
	}
	// Control characters take six bytes each in JSON: command lines of them
	// are counted so, and the answer still fits the runner protocol's body.
	ctl := strings.Repeat("\x01", queue.MaxCommandBytes)
	var odd []proctag.Proc
	for i := range 500 {
		odd = append(odd, proctag.Proc{PID: 10 + i, Turn: "t_1", Args: []string{ctl}, Started: now})
	}
	l := TurnProcesses(odd, "t_1", now)
	b, _ := json.Marshal(queue.Result{Processes: &l})
	if !l.More || len(b) > queue.MaxProcessBytes+64<<10 {
		t.Errorf("500 lines of control characters: %d bytes as JSON, more %v; want at most about %d and more", len(b), l.More, queue.MaxProcessBytes)
	}
}
