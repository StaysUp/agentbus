//go:build integration

package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// run_command across processes, control and a separate runner, in Copy: an
// agent changes a file, calls run_command, and changes the file again before
// its turn ends. The command runs as a shell turn in a copy made from the
// asker's copy at the call: it sees the file as it was at the call, not after,
// gets no AgentBus variable (so no turn token), and what it writes stays in
// its own copy. Its exit code and the end of its output come back to the
// asking session as a new turn, as a command's always did.
//
// OpenCode asks: in Copy, Claude Code's and codex's commands run in their own
// sandbox, which a command AgentBus runs would leave, so run_command refuses
// them there today.
func TestXProcRunCommandSeesTheCopyAtTheCall(t *testing.T) {
	t.Setenv("AB_TEST_OR_KEY", "test-key-value-run-command")
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	x := startServer(t)
	code, raw := x.post("/api/v0/agents", map[string]any{"name": "GLM", "harness": "opencode",
		"access": "openrouter", "model": "z-ai/glm-5.3-flash", "key_env": "AB_TEST_OR_KEY"})
	var ag struct {
		ID string `json:"id"`
	}
	if code != http.StatusCreated || json.Unmarshal(raw, &ag) != nil || ag.ID == "" {
		t.Fatalf("create the opencode agent: %d %s", code, raw)
	}
	mcpOut := filepath.Join(t.TempDir(), "mcp-out")
	line := `cat a.txt; echo "agentbus vars: $(env | grep -c '^AGENTBUS_')"; echo made > made-by-command.txt; exit 3`
	args, _ := json.Marshal(map[string]any{"name": "run_command", "arguments": map[string]any{"command": line}})
	x.setAgentEnv("AGENTBUS_FAKE_MCP_PROMPT=run it", "AGENTBUS_FAKE_MCP="+string(args), "AGENTBUS_FAKE_MCP_OUT="+mcpOut,
		"AGENTBUS_FAKE_WRITE_FIRST=a.txt=at the call\n", "AGENTBUS_FAKE_WRITE=a.txt=after the call\n")
	x.addRunner("far", folder)
	f := x.folders()[0]
	code, raw = x.post("/api/v0/workspaces", map[string]any{"machine": f.Machine, "folder_ref": f.Ref})
	var ws struct {
		Workspace string `json:"workspace"`
	}
	if code != 201 || json.Unmarshal(raw, &ws) != nil {
		t.Fatalf("workspace: %d %s", code, raw)
	}
	code, raw = x.post("/api/v0/sessions", map[string]any{"workspace": ws.Workspace})
	var sess struct {
		Session string `json:"session"`
	}
	if code != 201 || json.Unmarshal(raw, &sess) != nil {
		t.Fatalf("session: %d %s", code, raw)
	}
	type turnView struct {
		Turn struct {
			State  string `json:"state"`
			Prompt string `json:"prompt"`
		} `json:"turn"`
	}
	turnOf := func(id string) turnView {
		t.Helper()
		code, raw := x.get("/api/v0/turns/" + id)
		var v turnView
		if code != 200 || json.Unmarshal(raw, &v) != nil {
			t.Fatalf("GET /api/v0/turns/%s: %d %s", id, code, raw)
		}
		return v
	}
	ended := func(id string) turnView {
		t.Helper()
		var v turnView
		// A Copy turn waits for the runner's first wall probe, then starts
		// in the wall's stand-in: more than waitFor's five seconds.
		waitForN(t, "turn "+id+" to end", 30*time.Second, func() bool {
			v = turnOf(id)
			return v.Turn.State == "finished" || v.Turn.State == "failed" || v.Turn.State == "stopped"
		})
		return v
	}
	code, asking := x.startTurnX(map[string]any{"session": sess.Session, "agent": ag.ID, "prompt": "run it"})
	if code/100 != 2 {
		t.Fatalf("turn: %d %+v", code, asking)
	}
	if v := ended(asking.Turn); v.Turn.State != "finished" {
		t.Fatalf("the asking turn: %+v", v)
	}
	b, err := os.ReadFile(mcpOut)
	if err != nil {
		t.Fatalf("the run_command call left no answer: %v", err)
	}
	status, body, _ := strings.Cut(string(b), " ")
	var rpc struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	var res struct{ Command, State string }
	if status != "200" || json.Unmarshal([]byte(body), &rpc) != nil || rpc.Result.IsError || len(rpc.Result.Content) != 1 ||
		json.Unmarshal([]byte(rpc.Result.Content[0].Text), &res) != nil || !strings.HasPrefix(res.Command, "t_") || res.State != "queued" {
		t.Fatalf("run_command: %s", b)
	}
	if v := ended(res.Command); v.Turn.State != "failed" {
		t.Fatalf("the command's turn: %+v", v)
	}
	// Its result comes to the asking session as a new turn.
	var prompt string
	waitFor(t, "the command's result in the asking session", func() bool {
		code, raw := x.get("/api/v0/turns?session=" + sess.Session)
		var list struct {
			Turns []struct {
				ID string `json:"id"`
			} `json:"turns"`
		}
		if code != 200 || json.Unmarshal(raw, &list) != nil {
			return false
		}
		for _, tn := range list.Turns {
			if p := turnOf(tn.ID).Turn.Prompt; strings.Contains(p, "the command you asked AgentBus to run has ended") {
				prompt = p
				return true
			}
		}
		return false
	})
	for _, want := range []string{"Command: cat a.txt", "Id: " + res.Command + " (GET /api/v0/turns/" + res.Command + ")",
		"State: failed (exit)", "Exit code: 3", "at the call", "agentbus vars: 0"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the delivered prompt lacks %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "after the call") {
		t.Errorf("the command saw the file as it was after the call:\n%s", prompt)
	}
	// What it wrote stayed in its own copy: the asker's changes are its own.
	code, raw = x.get("/api/v0/workspaces/" + ws.Workspace + "/changes?fresh=true")
	if code != 200 || strings.Contains(string(raw), "made-by-command.txt") || !strings.Contains(string(raw), "a.txt") {
		t.Fatalf("the asker's changes: %d %s", code, raw)
	}
	// Its copy is put away once its turn ends.
	code, raw = x.get("/api/v0/workspaces")
	var all struct {
		Workspaces []struct {
			Workspace string     `json:"workspace"`
			Closed    *time.Time `json:"closed"`
			From      *struct {
				Workspace string `json:"workspace"`
			} `json:"from"`
		} `json:"workspaces"`
	}
	if code != 200 || json.Unmarshal(raw, &all) != nil {
		t.Fatalf("workspaces: %d %s", code, raw)
	}
	fork := ""
	for _, w := range all.Workspaces {
		if w.From != nil && w.From.Workspace == ws.Workspace {
			fork = w.Workspace
		}
	}
	if fork == "" {
		t.Fatalf("no workspace made from the asker's: %s", raw)
	}
	waitFor(t, "the command's copy to be put away", func() bool {
		code, raw := x.get("/api/v0/workspaces/" + fork)
		var w struct {
			Closed *time.Time `json:"closed"`
		}
		return code == 200 && json.Unmarshal(raw, &w) == nil && w.Closed != nil
	})
}
