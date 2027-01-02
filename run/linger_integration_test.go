//go:build integration

package run

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/proctest"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/testwait"
)

// lingerEngine is an engine whose agent is /bin/sh -c script, with a short
// done grace, and the lines it logs.
func lingerEngine(t *testing.T, script string) (*Engine, *store.Store, func() string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), settings.PolicyFile)
	writePerm(t, path, "")
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var logged strings.Builder
	e, err := New(Config{TurnTempRoot: testTurnTempRoot(t), TurnTempOwner: "test", Store: st, BaseURL: "http://127.0.0.1:1", ToolsFiles: t.TempDir(), Settings: settings.NewFiles(filepath.Dir(path)),
		DoneGrace: 50 * time.Millisecond, RunGrace: time.Second,
		Logf: func(f string, a ...any) { mu.Lock(); fmt.Fprintf(&logged, f+"\n", a...); mu.Unlock() },
		Wire: func(agent, baseURL string, _ Access) (Launch, error) {
			return Launch{Path: "/bin/sh", Args: []string{"-c", script}}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.StopAll(); st.Close() })
	return e, st, func() string { mu.Lock(); defer mu.Unlock(); return logged.String() }
}

// A harness that wrote the end of its turn and then waits on a process of its
// own (Claude Code on a background make gate, 2026-12-12) is ended a grace
// later, with what it waited on, and the turn ends as the harness's line
// said: completed for a result, failed with its words for an error result.
// Before, the run waited for the child's exit, which never came.
func TestLingeringChildEndsAsItsHarnessEndedIt(t *testing.T) {
	for _, tc := range []struct {
		name, result, state, why string
		code                     int
	}{
		{"a result", `{"type":"result","subtype":"success","session_id":"s1","result":"done"}`, store.TurnCompleted, "", 0},
		{"an error result", `{"type":"result","is_error":true,"session_id":"s1","result":"API Error: refused"}`, store.TurnFailed, "API Error: refused", -1},
		// No result, why in errors: a slow SessionEnd hook of the person's kept it up
		// (Claude Code 2.1.358, 2027-01-02). It read as completed.
		{"an error result with no result", `{"type":"result","subtype":"error_max_turns","is_error":true,"session_id":"s1","errors":["Reached maximum number of turns (2)"]}`, store.TurnFailed, "Reached maximum number of turns (2)", -1},
		// Its SIGTERM handler exits 0: the error result still says how it ended.
		{"an error result, then exit 0 on SIGTERM", `{"type":"result","is_error":true,"session_id":"s1","result":"API Error: refused"}`, store.TurnFailed, "API Error: refused", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pidFile := filepath.Join(t.TempDir(), "bg.pid")
			// The pid is written before the result, so the grace cannot end the
			// shell before it is known.
			trap := ""
			if strings.Contains(tc.name, "exit 0") {
				trap = `trap 'exit 0' TERM; `
			}
			script := trap + `sleep 3600 & echo $! > "` + pidFile + `.tmp"; mv "` + pidFile + `.tmp" "` + pidFile + `"; echo '` + tc.result + `'; wait`
			e, st, logged := lingerEngine(t, script)
			turn, err := e.Start(Request{Harness: "claude", Folder: t.TempDir(), Prompt: "hi"})
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			<-turn.Done()
			end := turn.Ended()
			if tc.code == 0 && end.ExitCode != 0 {
				t.Errorf("exit code %d, want 0: its harness ended the turn well", end.ExitCode)
			}
			if tc.code != 0 && end.ExitCode == 0 {
				t.Errorf("exit code 0, want the signal's: its harness ended the turn in an error")
			}
			if end.Stopped {
				t.Error("the turn reads stopped: nobody stopped it")
			}
			list, err := st.Turns(store.TurnQuery{Limit: 2})
			if err != nil || len(list.Turns) != 1 {
				t.Fatalf("Turns: %d turns, %v", len(list.Turns), err)
			}
			if got := list.Turns[0]; got.State != tc.state || got.Error != tc.why {
				t.Errorf("turn %s (%q), want %s (%q)", got.State, got.Error, tc.state, tc.why)
			}
			if !strings.Contains(logged(), "run.lingered") {
				t.Errorf("no run.lingered line in the log:\n%s", logged())
			}
			b, err := os.ReadFile(pidFile)
			if err != nil {
				t.Fatal(err)
			}
			bg, _ := strconv.Atoi(strings.TrimSpace(string(b)))
			if bg == 0 {
				t.Fatalf("pid file reads %q", b)
			}
			t.Cleanup(func() { _ = syscall.Kill(bg, syscall.SIGKILL) })
			testwait.Until(t, "the background process to be stopped", func() bool { return !proctest.Alive(bg) })
		})
	}
}

// A child that exits by itself after its result is not lingering, however
// long it took before the result: the grace counts from the result line.
func TestChildThatExitsAfterItsResultIsNotLingering(t *testing.T) {
	e, _, logged := lingerEngine(t, `echo '{"type":"result","session_id":"s1","result":"done"}'; exit 0`)
	turn, err := e.Start(Request{Harness: "claude", Folder: t.TempDir(), Prompt: "hi"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	<-turn.Done()
	if end := turn.Ended(); end.ExitCode != 0 || end.Stopped {
		t.Fatalf("ended %+v, want exit 0", end)
	}
	if strings.Contains(logged(), "run.lingered") {
		t.Errorf("a child that exited after its result was taken for lingering:\n%s", logged())
	}
}
