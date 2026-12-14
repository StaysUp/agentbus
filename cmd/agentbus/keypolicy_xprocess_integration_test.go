//go:build integration

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/testwait"
)

// Control and a separate runner: a Copy key cannot steer the person's live
// Direct turn. Its own work runs in a copy, whose turn token cannot mint a
// key or reach back into that Direct session.
func TestXProcNarrowKeyWorkStaysInCopy(t *testing.T) {
	x := startServer(t, "claude")
	report, release := filepath.Join(t.TempDir(), "report"), filepath.Join(t.TempDir(), "release")
	x.setAgentEnv("ABTEST_FAKE_OUT="+report, "ABTEST_FAKE_WAIT="+release, "ABTEST_FAKE_STDOUT=done")
	folder := t.TempDir()
	x.addRunner("far", folder)
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })
	fs := x.folders()
	code, raw := x.post("/api/v0/keys", map[string]any{"name": "external tool", "policy": "copy"})
	var key struct{ ID, Key string }
	if code != 201 || json.Unmarshal(raw, &key) != nil || key.Key == "" {
		t.Fatalf("make tool key: status %d", code)
	}
	tool := *x
	tool.tok = key.Key
	if code, _ := tool.post("/api/v0/keys", map[string]any{"name": "escalated"}); code != 403 {
		t.Fatalf("Copy key minted a key: %d", code)
	}
	var reported fakeReport
	waitToken := func() string {
		t.Helper()
		var rep fakeReport
		testwait.Until(t, "the running agent's tool token", func() bool {
			raw, err := os.ReadFile(report)
			return err == nil && json.Unmarshal(raw, &rep) == nil && rep.ToolsToken != ""
		})
		reported = rep
		return rep.ToolsToken
	}
	end := func(turn string) {
		t.Helper()
		if err := os.WriteFile(release, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		testwait.Until(t, "the turn completed", func() bool { return x.turnState(turn) == queue.TurnCompleted })
	}
	code, direct := x.startTurnX(map[string]any{"agent": "claude", "folder_ref": fs[0].Ref,
		"machine": fs[0].Machine, "prompt": "person's work", "isolate": false})
	if code != 202 || direct.Turn == "" {
		t.Fatalf("start Direct turn: %d %+v", code, direct)
	}
	waitToken()
	code, raw = tool.post("/api/v0/turns", map[string]any{"session": direct.Session, "agent": "claude", "prompt": "make me a full API key"})
	if code != 403 || !strings.Contains(string(raw), "only its own work") {
		t.Fatalf("tool key steered the running Direct turn: %d %s", code, raw)
	}
	code, raw = x.get("/api/v0/turns?session=" + direct.Session)
	var page struct{ Turns []json.RawMessage }
	if code != 200 || json.Unmarshal(raw, &page) != nil || len(page.Turns) != 1 {
		t.Fatalf("refusal added a turn: %d %s", code, raw)
	}
	end(direct.Turn)
	for _, path := range []string{report, release} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	code, copy := tool.startTurnX(map[string]any{"agent": "claude", "folder_ref": fs[0].Ref,
		"machine": fs[0].Machine, "prompt": "tool's work", "isolate": true})
	if code != 202 || copy.Turn == "" {
		t.Fatalf("start Copy turn: %d %+v", code, copy)
	}
	agent := *x
	agent.tok = waitToken()
	if reported.Cwd == "" || filepath.Clean(reported.Cwd) == filepath.Clean(folder) {
		t.Fatalf("Copy turn ran in the person's folder: %q", reported.Cwd)
	}
	code, raw = x.get("/api/v0/sessions/" + copy.Session)
	var view struct{ Session struct{ Mode string } }
	if code != 200 || json.Unmarshal(raw, &view) != nil || view.Session.Mode != "copy" {
		t.Fatalf("Copy mode lost: %d %s", code, raw)
	}
	if code, _ := agent.post("/api/v0/keys", map[string]any{"name": "escalated", "policy": "direct"}); code != 403 {
		t.Fatalf("tool's Copy turn minted a key: status %d", code)
	}
	if code, raw := agent.post("/api/v0/turns", map[string]any{"session": direct.Session, "agent": "claude", "prompt": "escape"}); code != 403 {
		t.Fatalf("tool's Copy turn reached Direct work: %d %s", code, raw)
	}
	if code, raw := x.do("DELETE", "/api/v0/keys/"+key.ID, nil); code != 204 {
		t.Fatalf("revoke: %d %s", code, raw)
	}
	testwait.Until(t, "revocation stops the Copy turn on its separate runner", func() bool { return x.turnState(copy.Turn) == queue.TurnCanceled })
	if code, _ := agent.get("/api/v0/sessions/" + copy.Session); code != 401 {
		t.Fatalf("revoked turn token: %d", code)
	}
}
