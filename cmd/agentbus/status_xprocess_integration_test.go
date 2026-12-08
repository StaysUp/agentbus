//go:build integration

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/testwait"
)

// statusAgent is a fake claude on x's runners that sets its own session's
// status to answered through call_api once the test writes the session's id
// to sessionFile, writes the tool's answer to toolOut, and then waits until
// something is at release.
type statusAgent struct {
	sessionFile, toolOut, release string
}

func newStatusAgent(t *testing.T, x *xproc) statusAgent {
	t.Helper()
	dir := t.TempDir()
	a := statusAgent{sessionFile: filepath.Join(dir, "session"), toolOut: filepath.Join(dir, "tool-result"),
		release: filepath.Join(dir, "release")}
	params, _ := json.Marshal(map[string]any{
		"name": "call_api", "arguments": map[string]any{
			"method": "POST", "path": "/api/v0/sessions/@session@/status", "body": map[string]any{"status": "answered"},
		},
	})
	settings := []string{"ABTEST_FAKE_AGENT=1", "ABTEST_FAKE_MCP=" + string(params), "ABTEST_FAKE_MCP_SESSION=" + a.sessionFile,
		"ABTEST_FAKE_MCP_OUT=" + a.toolOut, "ABTEST_FAKE_WAIT=" + a.release,
		`ABTEST_FAKE_STDOUT={"type":"result","subtype":"success","result":"answered","session_id":"status-resume"}`}
	// The real runner filters its own AGENTBUS_* variables from a turn.
	// Give this fake executable its controls in the launcher itself.
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	var launcher strings.Builder
	launcher.WriteString("#!/bin/sh\n")
	for _, setting := range settings {
		launcher.WriteString("export " + quote(setting) + "\n")
	}
	launcher.WriteString("exec " + quote(self) + " \"$@\"\n")
	bin := t.TempDir()
	if err := writeStandIn(bin, self); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(launcher.String()), 0o700); err != nil {
		t.Fatal(err)
	}
	x.setAgentEnv("PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"))
	return a
}

// start starts the agent's turn on the runner "far" and hands it its session,
// then waits for its call_api answer, which must be 200.
func (a statusAgent) start(t *testing.T, x *xproc) turnStart {
	t.Helper()
	fs := x.folders()
	code, turn := x.startTurnX(map[string]any{"agent": "claude", "folder_ref": fs[0].Ref,
		"machine": fs[0].Machine, "prompt": "set the thread status", "isolate": true})
	if code/100 != 2 || turn.Session == "" {
		t.Fatalf("start: %d %+v", code, turn)
	}
	writeAtOnce(t, a.sessionFile, turn.Session)
	testwait.Until(t, "the agent's call_api write", func() bool {
		if _, err := os.Stat(a.toolOut); err == nil {
			return true
		}
		for _, current := range x.turnsIn(turn.Session) {
			if current.State != "queued" && current.State != "running" {
				t.Fatalf("turn ended before call_api wrote its result: %+v", current)
			}
		}
		return false
	})
	b, err := os.ReadFile(a.toolOut)
	if err != nil || !strings.HasPrefix(string(b), "200 ") || strings.Contains(string(b), `"isError":true`) {
		t.Fatalf("call_api result: %v %s", err, b)
	}
	return turn
}

// writeAtOnce writes text to path so a reader never sees it half written.
func writeAtOnce(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path+".pending", []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".pending", path); err != nil {
		t.Fatal(err)
	}
}

// sessionStatus is GET /api/v0/sessions/{id}/status on control.
func sessionStatus(t *testing.T, x *xproc, session string) (status, turn string) {
	t.Helper()
	code, raw := x.get("/api/v0/sessions/" + session + "/status")
	var v struct {
		Status string `json:"status"`
		Turn   string `json:"turn"`
	}
	if code != 200 || json.Unmarshal(raw, &v) != nil {
		t.Fatalf("GET status: %d %s", code, raw)
	}
	return v.Status, v.Turn
}

// An agent sets its own thread status with call_api across control and a
// separate runner process. The write is observed while the agent still runs,
// so neither the turn's exit nor a runner's local state supplies the status.
func TestXProcAgentSetsSessionStatusThroughCallAPI(t *testing.T) {
	x := startServer(t, "claude")
	a := newStatusAgent(t, x)
	x.addRunner("far", t.TempDir())
	turn := a.start(t, x)
	testwait.Until(t, "answered in control's session record", func() bool {
		code, raw := x.get("/api/v0/sessions/" + turn.Session)
		var v struct {
			Session struct {
				Status string `json:"status"`
			} `json:"session"`
		}
		return code == 200 && json.Unmarshal(raw, &v) == nil && v.Session.Status == "answered"
	})
	if turns := x.turnsIn(turn.Session); len(turns) != 1 || turns[0].State != "running" {
		t.Fatalf("the agent should still be running when its status is visible: %+v", turns)
	}
	if !hasKind(x.recordKinds(turn.Session), "session.status_changed") {
		t.Fatal("control did not record the status change")
	}
	if err := os.WriteFile(a.release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}
