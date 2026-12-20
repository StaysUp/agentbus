//go:build integration && (darwin || linux)

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/proctest"
	"github.com/staysup/agentbus/store"
)

// alive says pid names a running process. A zombie is not running: kill(2)
// still reaches it, so its state is read from the kernel (proctest), never
// with ps, which a Copy turn's wall does not allow.
func alive(pid int) bool { return proctest.Alive(pid) }

// startToolRun starts a run whose fake agent starts a tool that outlives it,
// and returns the session, the agent's pid and the tool's pid. An unrelated
// `sleep` the test starts itself is returned too: stopping the run must not
// touch it.
func startToolRun(t *testing.T, svc *service, tok string, setsid bool) (string, int, int, int) {
	t.Helper()
	tool := filepath.Join(t.TempDir(), "tool")
	ownEnv(t).Setenv("ABTEST_FAKE_TOOL", tool)
	ownEnv(t).Setenv("ABTEST_FAKE_TOOL_SETSID", map[bool]string{true: "1"}[setsid])
	ownEnv(t).Setenv("ABTEST_FAKE_WAIT", filepath.Join(t.TempDir(), "never"))
	// The unrelated process reads a pipe the test holds open, so it ends only
	// when the test ends it. It was `sleep 30`, which a run slower than 30 s
	// outlived, and the check then read its own end as a stop that reached
	// outside the turn's tree (TestStopRouteEndsTheTurnsTree, 39.7 s at load
	// 42, 2026-12-06).
	other := exec.Command("cat")
	other.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	hold, err := other.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { hold.Close(); other.Process.Kill(); other.Wait() })
	code, out, raw := postRun(t, svc, tok, map[string]any{"agent": "codex", "folder": t.TempDir(), "prompt": "hi"})
	if code != http.StatusAccepted {
		t.Fatalf("%d %s", code, raw)
	}
	var agent, toolPID int
	waitFor(t, "the tool's pid", func() bool {
		b, err := os.ReadFile(tool)
		return err == nil && func() bool { _, err := fmt.Sscanf(string(b), "%d %d", &agent, &toolPID); return err == nil }()
	})
	t.Cleanup(func() { syscall.Kill(toolPID, syscall.SIGKILL) })
	return out["session"].(string), agent, toolPID, other.Process.Pid
}

func waitGone(t *testing.T, what string, pid int) {
	t.Helper()
	waitFor(t, fmt.Sprintf("%s (pid %d) to end", what, pid), func() bool { return !alive(pid) })
}

// Acceptance soak, 2026-11-06: after SIGTERM to codex, its `sleep 120` kept
// running with parent 1, in a process group of its own; the service
// signalled only the child's group. Stopping a turn now ends the child's
// whole tree, a tool in a session of its own included, and nothing else.
func TestStoppedTurnEndsItsTools(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		setsid bool
	}{
		// A tool in a group of its own stays in the child's session, which
		// counts at once.
		{"own group, stopped at once", false},
		// A tool in a session of its own is found through its parent, by a
		// poll that sees it before its agent stops.
		{"own session", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			svc := runService(t, home, nil, time.Second)
			tok := readToken(t, home)
			id, agent, tool, other := startToolRun(t, svc, tok, tc.setsid)
			if tc.setsid {
				tracked(t, svc, home, tok, id, tool)
			}
			// Stopped from outside, as the soak stopped codex.
			if err := syscall.Kill(agent, syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			c := waitClosed(t, svc.store, id)
			if c.ExitCode == nil || *c.ExitCode != 143 {
				t.Fatalf("run.ended %+v, want exit 143", c)
			}
			// run.ended is stored after the tree has ended.
			if alive(tool) {
				t.Fatalf("the tool (pid %d) outlived its stopped agent", tool)
			}
			if !alive(other) {
				t.Fatal("a process outside the run's tree was stopped")
			}
		})
	}
}

func TestServiceStopEndsToolsOfRuns(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	svc := runService(t, home, nil, time.Second)
	tok := readToken(t, home)
	id, _, tool, other := startToolRun(t, svc, tok, true)
	tracked(t, svc, home, tok, id, tool)
	svc.stop()
	waitGone(t, "the tool", tool) // stop returned, so this should hold at once
	if !alive(other) {
		t.Fatal("a process outside the run's tree was stopped")
	}
	st, err := store.Open(filepath.Join(home, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if c := closedEvent(runEvents(t, st, id)); c == nil || c.ExitCode == nil || *c.ExitCode != 143 {
		t.Fatalf("run.ended %+v, want exit 143", c)
	}
}

// A child that ends by itself ends what it left running too (0.6.16, the
// process sweep): a turn's end is the end of all it started. Before, only a
// stop ended the tree, and a finished turn's servers ran on. The tool here
// stays in the child's session, which the tree reads at the end; one that
// left the session is the process sweep's (TestXProcProcessSweep): /bin/sleep
// is one of Apple's, whose tag macOS does not show.
func TestFinishedTurnEndsItsTools(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	svc := runService(t, home, nil, time.Second)
	tok := readToken(t, home)
	ownEnv(t).Setenv("ABTEST_FAKE_EXIT", "0")
	tool := filepath.Join(t.TempDir(), "tool")
	ownEnv(t).Setenv("ABTEST_FAKE_TOOL", tool)
	ownEnv(t).Setenv("ABTEST_FAKE_TOOL_SETSID", "")
	code, out, raw := postRun(t, svc, tok, map[string]any{"agent": "codex", "folder": t.TempDir(), "prompt": "hi"})
	if code != http.StatusAccepted {
		t.Fatalf("%d %s", code, raw)
	}
	waitClosed(t, svc.store, out["session"].(string))
	var agent, pid int
	b, _ := os.ReadFile(tool)
	if _, err := fmt.Sscanf(string(b), "%d %d", &agent, &pid); err != nil {
		t.Fatalf("tool file %q", b)
	}
	defer syscall.Kill(pid, syscall.SIGKILL)
	// run.ended is stored after the tree has ended.
	if alive(pid) {
		t.Fatalf("a finished turn's tool (pid %d) outlived it", pid)
	}
}

// tracked waits until the tree of the session's running turn has taken the
// tool in: its poll saw it through its parent, the agent. The runner, a
// process of its own, says so in its log.
func tracked(t *testing.T, svc *service, home, tok, session string, tool int) {
	t.Helper()
	line := fmt.Sprintf("run.tree session=%s turn=%s pid=%d joined", session, turnOf(t, svc, tok, session).ID, tool)
	waitFor(t, "the turn's tree to take the tool in", func() bool {
		b, _ := os.ReadFile(filepath.Join(upRunnerState(home), "logs", "runner.log"))
		return strings.Contains(string(b), line)
	})
}

// turnOf is the one turn of session, from GET /api/v0/turns.
func turnOf(t *testing.T, svc *service, tok, session string) store.Turn {
	t.Helper()
	code, out := getAPI(t, svc, tok, "/api/v0/turns?session="+session)
	var list store.TurnList
	if err := json.Unmarshal([]byte(out), &list); code != http.StatusOK || err != nil || len(list.Turns) != 1 {
		t.Fatalf("GET /turns: %d %s", code, out)
	}
	return list.Turns[0]
}

// POST /api/v0/turns/{id}/stop ends the turn's whole tree, a tool in a
// session of its own included, and nothing else. Its run.ended and the
// turn list say the person stopped it. A child that ignores SIGTERM gets
// SIGKILL after the grace period. Once it has ended, a stop gets 409; a turn
// no event names gets 404.
func TestStopRouteEndsTheTurnsTree(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		ignoreTerm bool
		want       int
	}{{"agent stops on SIGTERM", false, 143}, {"agent ignores SIGTERM", true, 137}} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			svc := runService(t, home, nil, time.Second)
			tok := readToken(t, home)
			if tc.ignoreTerm {
				ownEnv(t).Setenv("ABTEST_FAKE_IGNORE_TERM", "1")
			}
			id, agent, tool, other := startToolRun(t, svc, tok, true)
			tracked(t, svc, home, tok, id, tool)
			turn := turnOf(t, svc, tok, id).ID
			// Two stops at once, and the turn stops once. The first to
			// arrive gets 202. Nothing makes the second arrive before the
			// turn ends: an agent that obeys SIGTERM ends within about one
			// heartbeat of the first stop, and a stop after that gets 409.
			// One that ignores SIGTERM runs on for the grace period, so
			// there both get 202.
			codes := make(chan int, 2)
			for i := 0; i < 2; i++ {
				go func() {
					code, _, _ := postAPI(t, svc, tok, "/api/v0/turns/"+turn+"/stop", nil)
					codes <- code
				}()
			}
			accepted := 0
			for i := 0; i < 2; i++ {
				switch code := <-codes; {
				case code == http.StatusAccepted:
					accepted++
				case code == http.StatusConflict && !tc.ignoreTerm:
				default:
					t.Errorf("stop: %d, want 202", code)
				}
			}
			if accepted == 0 {
				t.Error("no stop got 202")
			}
			// The tool, which ignores SIGTERM too (it inherits the agent's
			// ignored signal), gets SIGKILL with the agent. (Whether it got
			// it at the stop's one deadline, not a grace later, was read as
			// a time; no time is read now.)
			c := waitClosed(t, svc.store, id)
			if c.ExitCode == nil || *c.ExitCode != tc.want || !c.Stopped {
				t.Fatalf("run.ended %+v, want exit %d and stopped", c, tc.want)
			}
			if alive(agent) || alive(tool) {
				t.Fatalf("the agent (pid %d) or its tool (pid %d) outlived the stop", agent, tool)
			}
			if !alive(other) {
				t.Fatal("a process outside the turn's tree was stopped")
			}
			if tr := turnOf(t, svc, tok, id); !tr.Stopped || tr.State != store.TurnCanceled {
				t.Errorf("listed turn %+v, want stopped", tr)
			}
			if code, _, raw := postAPI(t, svc, tok, "/api/v0/turns/"+turn+"/stop", nil); code != http.StatusConflict {
				t.Errorf("stop after it ended: %d %s, want 409", code, raw)
			}
			if code, _, raw := postAPI(t, svc, tok, "/api/v0/turns/t_0000000000000000/stop", nil); code != http.StatusNotFound {
				t.Errorf("stop of an unknown turn: %d %s, want 404", code, raw)
			}
		})
	}
}
