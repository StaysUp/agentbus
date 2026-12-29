//go:build integration

package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// An agent whose package needs codex, on a machine whose label says it is there
// and is wrong: its turn is made, and ends failed with the package's own words
// on how to install it. An agent whose package says nothing keeps the harness's
// own hint, and its turn needs no label. The runner is a process of its own.
func TestXProcAMissingNeedsHowEndsTheTurn(t *testing.T) {
	t.Parallel()
	reg := t.TempDir()
	if err := os.Mkdir(filepath.Join(reg, "agents"), 0o700); err != nil {
		t.Fatal(err)
	}
	const how = "Ask Sam to put codex on the build box."
	for name, needs := range map[string]string{"told": "needs: {runner: [{name: codex, how: " + how + "}]}\n", "plain": ""} {
		doc := "package: " + name + "\nkind: agent\nversion: 1\ntitle: T\ndescription: Made up.\n" + needs +
			"spec: {name: " + name + ", harness: codex, access: subscription, mode: direct}\n"
		if err := os.WriteFile(filepath.Join(reg, "agents", name+".yaml"), []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	x := startServerEnv(t, []string{"AGENTBUS_TEST_PACKAGES=" + reg})
	x.setAgentEnv("PATH=" + fakeAgentOnlyDir(t, "claude") + ":/usr/bin:/bin")
	x.addRunner("box", t.TempDir())
	f := x.folders()[0]
	if code, raw := x.do("PUT", "/api/v0/runners/"+f.Machine+"/labels/codex", nil); code != http.StatusOK {
		t.Fatalf("the label: %d %s", code, raw)
	}
	for name, want := range map[string]string{"told": how, "plain": "Install the Codex CLI (npm install -g @openai/codex)"} {
		code, raw := x.post("/api/v0/agents", map[string]any{"home": "person", "box": "none", "from": map[string]any{"package": name}})
		var ag struct {
			ID    string `json:"id"`
			Ready bool   `json:"ready"`
			Why   string `json:"why"`
		}
		if code != http.StatusCreated || json.Unmarshal(raw, &ag) != nil || !ag.Ready || ag.Why != "" {
			t.Fatalf("%s: %d %s", name, code, raw)
		}
		code, st := x.startTurnX(map[string]any{"agent": ag.ID, "prompt": "hi", "folder_ref": f.Ref, "machine": f.Machine, "mode": "direct"})
		if code/100 != 2 || st.Turn == "" {
			t.Fatalf("%s, its turn: %d %+v", name, code, st)
		}
		x.waitTurnEnd(st.Turn, "failed")
		if _, why := x.turnOf(st.Turn); !strings.HasPrefix(why, "agent codex cannot start: the program codex is not on the service's PATH. "+want) || (name == "told") == strings.Contains(why, "npm install") || !strings.HasSuffix(why, " If it is installed, start agentbus from a shell where codex runs.") {
			t.Errorf("%s, its turn ended with %q", name, why)
		}
	}
}

// A turn runs only on a machine that has what its agent's package needs, with
// control and two runners as processes of their own: it was asked first, and
// the machine without takes the next turn, of an agent made by hand, and leaves
// it. It runs once the machine with it is back. One that needs a system neither
// machine runs is refused as it is asked for.
func TestXProcATurnWaitsForTheMachineItsPackageNeeds(t *testing.T) {
	t.Parallel()
	reg := t.TempDir()
	if err := os.Mkdir(filepath.Join(reg, "agents"), 0o700); err != nil {
		t.Fatal(err)
	}
	doc := "package: keeper\nkind: agent\nversion: 1\ntitle: T\ndescription: Made up.\nneeds: {runner: [{name: browseros, version: '>=1.2', how: Install BrowserOS.}, {os: " + runtime.GOOS + ", how: Use it.}]}\n" +
		"spec: {name: Keeper, harness: claude, access: subscription, mode: direct}\n"
	if err := os.WriteFile(filepath.Join(reg, "agents", "keeper.yaml"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	doc = "package: elsewhere\nkind: agent\nversion: 1\ntitle: T\ndescription: Made up.\nneeds: {runner: [{os: windows, how: Use it.}]}\n" +
		"spec: {name: elsewhere, harness: claude, access: subscription, mode: direct}\n"
	if err := os.WriteFile(filepath.Join(reg, "agents", "elsewhere.yaml"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	x := startServerEnv(t, []string{"AGENTBUS_TEST_PACKAGES=" + reg}, "claude")
	x.setAgentEnv("ABTEST_FAKE_MARK=made.txt")
	x.addRunner("without")
	x.addRunner("with")
	with, ok := x.runnerNamed("with")
	if !ok {
		t.Fatal("no runner with")
	}
	if code, raw := x.do("PUT", "/api/v0/runners/"+with.ID+"/labels/browseros@1.10", nil); code != http.StatusOK {
		t.Fatalf("the label: %d %s", code, raw)
	}
	agent := func(body map[string]any) string {
		t.Helper()
		body["box"] = "none"
		code, raw := x.post("/api/v0/agents", body)
		var ag struct {
			ID string `json:"id"`
		}
		if code != http.StatusCreated || json.Unmarshal(raw, &ag) != nil {
			t.Fatalf("the agent: %d %s", code, raw)
		}
		return ag.ID
	}
	ask := func(id string) string {
		t.Helper()
		code, st := x.startTurnX(map[string]any{"agent": id, "prompt": "hi"})
		if code != http.StatusAccepted || st.Turn == "" {
			t.Fatalf("the turn: %d %+v", code, st)
		}
		return st.Turn
	}
	// A system neither runs: refused as it is asked for, with what is missing.
	elsewhere := agent(map[string]any{"from": map[string]any{"package": "elsewhere"}})
	if code, raw := x.post("/api/v0/turns", map[string]any{"agent": elsewhere, "prompt": "hi"}); code != http.StatusConflict ||
		!strings.Contains(string(raw), "No machine has Windows, which elsewhere needs (package elsewhere). Connect a Windows machine.") {
		t.Fatalf("a turn no machine can run: %d %s", code, raw)
	}
	keeper := agent(map[string]any{"from": map[string]any{"package": "keeper"}})
	hand := agent(map[string]any{"name": "Hand", "harness": "claude", "access": "subscription", "mode": "direct"})
	x.stopRunner("with")
	waits, runs := ask(keeper), ask(hand)
	x.waitTurnEnd(runs, "completed")
	if state, machine := x.turnMachine(waits); state != "submitted" || machine != "" {
		t.Fatalf("the turn whose needs that machine lacks: %s on %q, want it waiting", state, machine)
	}
	x.runRunnerAt(x.base, "with", x.runnerHomes["with"])
	x.waitTurnEnd(waits, "completed")
	if _, machine := x.turnMachine(waits); machine != with.ID {
		t.Errorf("it ran on %s, want %s", machine, with.ID)
	}
}
