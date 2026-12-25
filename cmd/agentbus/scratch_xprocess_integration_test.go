//go:build integration

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
)

// Sessions with no working folder, with control and each runner a process of its
// own.

// scratchOn is session's scratch on runner name, and whether it is there.
func scratchOn(x *xproc, name, session string) (string, bool) {
	p := filepath.Join(scratchIn(workOf(x.runnerHomes[name])), session)
	_, err := os.Stat(p)
	return p, err == nil
}

// firstOf starts a first turn of agent with no folder and waits for its end.
func firstOf(t *testing.T, x *xproc, agent, prompt string) turnStart {
	t.Helper()
	code, raw := x.post("/api/v0/turns", map[string]any{"agent": agent, "prompt": prompt})
	var st turnStart
	if code != 202 || json.Unmarshal(raw, &st) != nil || st.Session == "" || st.Turn == "" {
		t.Fatalf("a first turn with no folder: %d %s", code, raw)
	}
	if state, why := waitEndedState(t, x, st.Turn); state != queue.TurnCompleted {
		t.Fatalf("the first turn: %s %q", state, why)
	}
	return st
}

// One call starts work on either of two runners that hold no folder. The turn
// runs in its session's scratch, boxed unless its agent asks otherwise, and the
// session stays on that runner. The record names no folder of it.
func TestXProcAFirstTurnWithNoFolder(t *testing.T) {
	t.Parallel()
	for box, wall := range map[string]string{"": "copy", "none": "direct"} {
		t.Run("box="+box, func(t *testing.T) {
			t.Parallel()
			x := startServerEnv(t, nil, "claude")
			x.setAgentEnv("ABTEST_FAKE_MARK=made.txt")
			x.addRunner("one")
			x.addRunner("two")
			agent := boxAgent(t, x, "Writer", box)
			st := firstOf(t, x, agent, "hi")
			if l := wallLevelOf(t, x, st.Session, st.Turn); l != wall {
				t.Errorf("its wall is %q, want %q", l, wall)
			}
			on, off := "one", "two"
			if _, there := scratchOn(x, on, st.Session); !there {
				on, off = off, on
			}
			dir, there := scratchOn(x, on, st.Session)
			if _, err := os.Stat(filepath.Join(dir, "made.txt")); !there || err != nil {
				t.Fatalf("what the turn wrote is in no runner's scratch: %v", err)
			}
			kept := filepath.Join(dir, "kept.txt")
			if err := os.WriteFile(kept, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			for i := range 3 {
				next := startAs(t, x, x.tok, st.Session, agent, "more")
				if state, why := waitEndedState(t, x, next.Turn); state != queue.TurnCompleted {
					t.Fatalf("turn %d: %s %q", i+2, state, why)
				}
			}
			if _, err := os.Stat(kept); err != nil {
				t.Errorf("the scratch did not last: %v", err)
			}
			if _, there := scratchOn(x, off, st.Session); there {
				t.Errorf("a later turn ran on %s, away from the session's files", off)
			}
			_, raw := x.get("/api/v0/sessions/" + st.Session + "/events")
			if strings.Contains(string(raw), dir) || strings.Contains(string(raw), workOf(x.runnerHomes[on])) {
				t.Error("the record names the scratch's path on its machine")
			}
			for _, e := range x.sessionEvents(st.Session) {
				if e.FolderRef != "" || e.Kind == event.WorkspaceCreated {
					t.Errorf("%s says a folder: %q", e.Kind, e.FolderRef)
				}
			}
		})
	}
}

// An agent asked from a session with no folder, and a command it hands over,
// work in the same scratch, and their results come back to it.
func TestXProcAskedFromScratch(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"ask_agent", "run_command"} {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()
			x := startServerEnv(t, nil, "claude")
			lead := boxAgent(t, x, "Lead", "")
			helper := boxAgent(t, x, "Helper", "")
			in := map[string]any{"agent": helper, "prompt": "help"}
			if tool == "run_command" {
				in = map[string]any{"command": "echo made > by-command.txt"}
			}
			args, _ := json.Marshal(map[string]any{"name": tool, "arguments": in})
			out := filepath.Join(t.TempDir(), "mcp-out")
			x.setAgentEnv("ABTEST_FAKE_MARK=made.txt", "ABTEST_FAKE_MCP_PROMPT=ask it", "ABTEST_FAKE_MCP="+string(args), "ABTEST_FAKE_MCP_OUT="+out)
			x.addRunner("one")
			st := firstOf(t, x, lead, "ask it")
			var asked string
			if tool == "run_command" {
				asked = commandOf(t, out)
			} else {
				b, err := os.ReadFile(out)
				if err != nil {
					t.Fatal(err)
				}
				_, body, _ := strings.Cut(string(b), " ")
				isErr, text := mcpReply(t, 200, []byte(body))
				if isErr {
					t.Fatalf("ask_agent: %s", text)
				}
				asked = askedTurn(t, text).Turn
			}
			if state, why := waitEndedState(t, x, asked); state != queue.TurnCompleted {
				t.Fatalf("the asked turn: %s %q", state, why)
			}
			dirs, err := os.ReadDir(scratchIn(workOf(x.runnerHomes["one"])))
			if err != nil || len(dirs) != 1 || dirs[0].Name() != st.Session {
				t.Fatalf("scratch folders: %v (%v), want the asker's alone", dirs, err)
			}
			if dir, _ := scratchOn(x, "one", st.Session); tool == "run_command" {
				if _, err := os.Stat(filepath.Join(dir, "by-command.txt")); err != nil {
					t.Errorf("the command did not run in the scratch: %v", err)
				}
			}
			waitFor(t, "the result as the asker's next turn", func() bool {
				n := 0
				for _, h := range x.turnsIn(st.Session) {
					if h.State == queue.TurnCompleted {
						n++
					}
				}
				return n >= 2
			})
		})
	}
}

// Removing the session takes its scratch from its runner.
func TestXProcScratchGoesWithItsSession(t *testing.T) {
	t.Parallel()
	x := startServerEnv(t, nil, "claude")
	x.setAgentEnv("ABTEST_FAKE_MARK=made.txt")
	x.addRunner("one")
	agent := boxAgent(t, x, "Writer", "")
	gone, stays := firstOf(t, x, agent, "hi"), firstOf(t, x, agent, "hi")
	lifeArchive(t, x, gone.Session, true)
	waitFor(t, "the scratch to go", func() bool { _, there := scratchOn(x, "one", gone.Session); return !there })
	if _, there := scratchOn(x, "one", stays.Session); !there {
		t.Error("another session's scratch went too")
	}
}
