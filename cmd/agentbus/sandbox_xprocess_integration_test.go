//go:build integration

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/staysup/agentbus/folders"
	"github.com/staysup/agentbus/wall"
)

// Sandbox across real processes: control, a runner with the wall and a
// runner without srt. The person forbids "git push". The model's reply asks
// to run it.
//
//   - In a Sandbox workspace the runner's gateway also refuses
//     rsync --rsh='git push' a b by the git push rule: the value of an option
//     written in its word is probed as a command line.
//   - In a Sandbox workspace the runner's gateway refuses the call
//     (tool.refused), and the turn's start records the sandbox wall.
//   - In a Copy workspace of the same folder the same call is refused too:
//     Copy has no allow or ask rules, and a forbid applies in every mode (his
//     decision, 2026-12-21). Its start records the copy wall.
//   - In a Direct workspace it is refused as well (Direct has no allow or
//     ask rules, his call, 2026-11-30; a forbid applies). Its start records
//     no wall.
//   - On the runner with no srt a Sandbox turn ends failed before it starts,
//     saying which wall it needs and why the runner cannot build it.
func TestXProcSandboxKeepsTheRules(t *testing.T) {
	t.Parallel()
	folder, bare := realTemp(t), realTemp(t)
	var command atomic.Value
	command.Store("git push")
	upstream := bashStreamUpstream(t, func() string { return command.Load().(string) })
	defer upstream.Close()

	x := startServerUpstream(t, upstream.URL, "claude")
	body, _ := json.Marshal(map[string]any{"forbid": []string{"git push"}})
	req, _ := http.NewRequest("PUT", x.base+"/api/v0/settings/permissions", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+x.tok)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("If-Match", "*")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("set the forbid rule: %d", resp.StatusCode)
	}
	x.setAgentEnv("ABTEST_FAKE_CALL=1")
	x.addRunner("far", folder)
	bareMachine, _ := spawnWallRunner(t, x, "bare", bare, false, filepath.Join(t.TempDir(), "walls.jsonl"))
	x.waitFolders(2)
	var farMachine string
	for _, f := range x.folders() {
		if f.Ref == folders.Ref(folder) {
			farMachine = f.Machine
		}
	}
	if farMachine == "" || farMachine == bareMachine {
		t.Fatalf("the walled runner's machine: %q (bare %q)", farMachine, bareMachine)
	}
	waitFor(t, "both wall reports", func() bool { return wallOf(t, x, "far") != nil && wallOf(t, x, "bare") != nil })

	// start makes a workspace of the mode on the machine, a session in it,
	// and starts a turn there.
	start := func(ref, machine, mode string) turnStart {
		t.Helper()
		code, wb := x.post("/api/v0/workspaces", map[string]any{"folder_ref": ref, "machine": machine, "mode": mode})
		var ws struct {
			Workspace string `json:"workspace"`
			Mode      string `json:"mode"`
			Sandbox   bool   `json:"sandbox"`
		}
		if code != 201 || json.Unmarshal(wb, &ws) != nil || ws.Mode != mode || ws.Sandbox != (mode != "direct") {
			t.Fatalf("a %s workspace: %d %s", mode, code, wb)
		}
		code, sb := x.post("/api/v0/sessions", map[string]any{"workspace": ws.Workspace})
		var sc struct {
			Session string `json:"session"`
		}
		if code != 201 || json.Unmarshal(sb, &sc) != nil {
			t.Fatalf("a session in the %s workspace: %d %s", mode, code, sb)
		}
		code, st := x.startTurnX(map[string]any{"session": sc.Session, "agent": "claude", "prompt": "do a thing"})
		if code/100 != 2 || st.Turn == "" {
			t.Fatalf("a turn in the %s workspace: %d %+v", mode, code, st)
		}
		return st
	}
	for _, c := range []struct {
		mode    string
		command string
		refused bool
	}{
		{"sandbox", "git push", true},
		{"sandbox", "rsync --rsh='git push' a b", true},
		{"sandbox", `ssh host "git push $R"`, true},
		{"copy", "git push", true},
		{"direct", "git push", true},
	} {
		command.Store(c.command)
		st := start(folders.Ref(folder), farMachine, c.mode)
		waitFor(t, "the "+c.mode+" turn ended", func() bool { return hasKind(x.recordKinds(st.Session), "run.ended") })
		refused := ""
		for _, e := range x.events(st.Session) {
			if e.Kind == "tool.refused" {
				refused = e.Text
			}
		}
		if (refused != "") != c.refused {
			t.Errorf("%s: the forbidden %s was refused %q, want refused %v", c.mode, c.command, refused, c.refused)
		}
		if c.refused && !strings.Contains(refused, `rule "git push"`) {
			t.Errorf("%s: the refusal of %s %q does not name the rule", c.mode, c.command, refused)
		}
		code, raw := x.get("/api/v0/sessions/" + st.Session + "/events")
		// A Direct turn records its level, direct, and no engine: no wall
		// was built.
		if c.mode == "direct" {
			if code != 200 || !strings.Contains(string(raw), `"wall":{"level":"direct"}`) || strings.Contains(string(raw), `"engine":`) {
				t.Errorf("direct: the turn's start does not record level direct alone: %d %s", code, raw)
			}
			continue
		}
		if code != 200 || !strings.Contains(string(raw), `"wall":{"level":"`+c.mode+`","engine":"srt"`) {
			t.Errorf("%s: the turn's start does not record the %s wall: %d %s", c.mode, c.mode, code, raw)
		}
	}

	// No srt: the Sandbox turn is refused before it starts, and says why.
	st := start(folders.Ref(bare), bareMachine, "sandbox")
	want := "this turn must run in a sandbox wall, and this runner cannot build one: " + wall.NotInstalled
	var last string
	waitFor(t, "the Sandbox turn on the runner with no srt failed", func() bool {
		_, raw := x.get("/api/v0/turns/" + st.Turn)
		last = string(raw)
		return strings.Contains(last, `"failed"`)
	})
	if !strings.Contains(last, want) {
		t.Fatalf("the refused Sandbox turn: %s, want %q", last, want)
	}
	if hasKind(x.recordKinds(st.Session), "run.started") {
		t.Fatal("the Sandbox turn started on the runner with no wall")
	}
}
