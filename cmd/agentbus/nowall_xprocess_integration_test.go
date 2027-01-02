//go:build integration

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/staysup/agentbus/folders"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
)

// spawnOwnRunner starts agentbus runner in its own process, signed in to
// control, owning folder, with a PATH of the fake agent and the system's own
// folders. It answers the runner's machine and its data folder.
func spawnOwnRunner(t *testing.T, x *xproc, name, folder string, extra ...string) (machine, home string) {
	t.Helper()
	home = t.TempDir()
	signInRunner(t, x.base, x.tok, home, name)
	t.Cleanup(func() {
		if t.Failed() {
			b, _ := os.ReadFile(filepath.Join(stateOf(home), "logs", "service.log"))
			t.Logf("runner %s service.log:\n%s", name, b)
		}
	})
	dir := fakeAgentDir(t)
	env := append(ownEnv(t).Environ(), runnerFolderEnv(home), "PATH="+dir+string(os.PathListSeparator)+"/usr/bin:/bin", "ABTEST_FAKE_AGENT=1",
		"ANTHROPIC_BASE_URL=", "OPENAI_BASE_URL=", "CODEX_HOME="+t.TempDir(), "ABTEST_FAKE_MARK=made.txt")
	env = append(env, extra...)
	x.spawn(t, "runner:"+name, []string{"runner", "-server", x.base, "-name", name, "-folder", folder, "-replay=false"}, env, reRunnerReady)
	fr, err := runnerFolders(home)
	if err != nil {
		t.Fatal(err)
	}
	machineCopies.Store(string(fr.Machine()), newCopies(home))
	return fr.Machine(), home
}

// wallOf is the wall report control lists for the runner named name, or nil.
func wallOf(t *testing.T, x *xproc, name string) map[string]any {
	t.Helper()
	code, raw := x.get("/api/v0/runners")
	var l struct {
		Runners []struct {
			Name string         `json:"name"`
			Wall map[string]any `json:"wall"`
		} `json:"runners"`
	}
	if code != 200 || json.Unmarshal(raw, &l) != nil {
		t.Fatalf("GET /api/v0/runners: %d %s", code, raw)
	}
	for _, r := range l.Runners {
		if r.Name == name {
			return r.Wall
		}
	}
	return nil
}

// A runner process of its own with control takes every turn: of an agent
// stored with the box, on Claude Code and on codex, and a command. No turn
// waits for a wall or is refused for one, the runner reports none, and each
// turn's start says direct.
func TestXProcAMachineWithoutSrtTakesEveryTurn(t *testing.T) {
	t.Parallel()
	x := startServerEnv(t, nil, "claude", "codex")
	at := map[string]string{"bare": realTemp(t)} // the machine's folder, by its runner's name
	machines := map[string]string{}
	machines["bare"], _ = spawnOwnRunner(t, x, "bare", at["bare"], x.agentEnv...)
	x.waitFolders(1)
	stored := map[string]string{"shell": "shell"}
	var left []ids.AgentID
	for _, h := range []string{"claude", "codex"} {
		stored[h] = agentOf(t, x, map[string]any{"name": "Stored " + h, "harness": h, "access": "subscription"})
		left = append(left, ids.AgentID(stored[h]))
	}
	x.leaveAsEarlier(&leftByEarlier{boxed: left, beforeLogin: left})
	for name, folder := range at {
		for h, agent := range stored {
			code, st := x.startTurnX(map[string]any{"folder_ref": folders.Ref(folder), "machine": machines[name], "agent": agent, "prompt": "echo ran > made.txt"})
			if code/100 != 2 {
				t.Fatalf("%s on %s: %d %+v", h, name, code, st)
			}
			if state, why := waitEndedState(t, x, st.Turn); state != queue.TurnCompleted {
				t.Fatalf("%s on %s: %s %q", h, name, state, why)
			}
			if l := wallLevelOf(t, x, st.Session, st.Turn); l != "direct" {
				t.Errorf("%s on %s: wall %q, want direct", h, name, l)
			}
			made := filepath.Join(folder, "made.txt")
			if _, err := os.Stat(made); err != nil {
				t.Errorf("%s on %s did not run in the folder: %v", h, name, err)
			}
			_ = os.Remove(made)
		}
		if w := wallOf(t, x, name); w != nil {
			t.Errorf("runner %s reports a wall: %v", name, w)
		}
	}
}
