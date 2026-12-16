//go:build integration

package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #392 step 2 across processes (control and a separate runner): a turn the
// cost cap binds holds [limits] hold_usd_per_turn against its tree from when
// it is asked for until it ends. The hold is set on control only. A lead asks
// for a worker, which runs on the runner and holds $0.60 of the $1.00 cap;
// while it runs, the worker's own ask is refused, since its hold would take
// the tree past the cap though nothing has been spent. The worker's
// turn.started, sent by the runner, carries the hold its job was made with.
func TestXProcAskedTurnHoldsAgainstTheCostCap(t *testing.T) {
	folder := t.TempDir()
	x := startServer(t, "claude")
	req, _ := http.NewRequest("PATCH", x.base+"/api/v0/settings/permissions",
		strings.NewReader(`{"limits":{"max_cost_usd_per_tree":1,"hold_usd_per_turn":0.6}}`))
	req.Header.Set("Authorization", "Bearer "+x.tok)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("If-Match", "*")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("set the cap and the hold: %v %v", err, resp)
	}
	resp.Body.Close()
	save := func(name, mode string) string {
		t.Helper()
		code, raw := x.post("/api/v0/agents", map[string]any{"name": name, "harness": "claude", "access": "subscription", "mode": mode})
		var a struct {
			ID string `json:"id"`
		}
		if code != 201 || json.Unmarshal(raw, &a) != nil || a.ID == "" {
			t.Fatalf("save %s: %d %s", name, code, raw)
		}
		return a.ID
	}
	lead, worker := save("Lead", "direct"), save("Worker", "copy")
	out, again := filepath.Join(t.TempDir(), "mcp-out"), filepath.Join(t.TempDir(), "mcp2-out")
	call, _ := json.Marshal(map[string]any{"name": "start_agent", "arguments": map[string]any{"agent": worker, "prompt": "do the work"}})
	call2, _ := json.Marshal(map[string]any{"name": "start_agent", "arguments": map[string]any{"agent": worker, "prompt": "more work"}})
	x.setAgentEnv("ABTEST_FAKE_MCP_PROMPT=ask someone", "ABTEST_FAKE_MCP="+string(call), "ABTEST_FAKE_MCP_OUT="+out,
		"ABTEST_FAKE_MCP2="+string(call2), "ABTEST_FAKE_MCP2_CONTAINS=do the work", "ABTEST_FAKE_MCP2_OUT="+again,
		`ABTEST_FAKE_STDOUT={"type":"result","subtype":"success","result":"done","session_id":"cost-hold"}`)
	x.addRunner("far", folder)
	waitWallReport(t, x, "far")
	fs := x.folders()
	code, st := x.startTurnX(map[string]any{"agent": lead, "folder_ref": fs[0].Ref, "machine": fs[0].Machine, "prompt": "ask someone", "isolate": false})
	if code/100 != 2 {
		t.Fatalf("the lead's turn: %d %+v", code, st)
	}
	// The lead's ask is accepted: $0.60 held of $1.00.
	turn, session, _ := askedWork(t, out)

	// The worker's ask, made while it runs on the runner, is refused.
	var b []byte
	waitFor(t, "the worker's ask", func() bool { var err error; b, err = os.ReadFile(again); return err == nil && len(b) > 0 })
	if !strings.Contains(string(b), "$1.00 in all") || !strings.Contains(string(b), "hold $0.60 more") || !strings.Contains(string(b), "would hold $0.60") {
		t.Fatalf("the worker's ask past the cap with its hold: %s, want the cap naming $0.60 held", b)
	}
	x.waitTurnEnd(turn, "completed")

	// The runner's turn.started of the worker carries its job's hold.
	code, raw := x.get("/api/v0/sessions/" + session + "/events")
	if code != 200 {
		t.Fatalf("GET events: %d %s", code, raw)
	}
	var page struct {
		Events []struct {
			Kind    string  `json:"kind"`
			Turn    string  `json:"turn"`
			HeldUSD float64 `json:"held_usd"`
		} `json:"events"`
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatalf("events: %v: %s", err, raw)
	}
	found := false
	for _, e := range page.Events {
		if e.Kind == "turn.started" && e.Turn == turn {
			found = true
			if e.HeldUSD != 0.6 {
				t.Errorf("the worker's turn.started holds $%.2f, want $0.60", e.HeldUSD)
			}
		}
	}
	if !found {
		t.Fatalf("no turn.started of the worker's turn %s in its session", turn)
	}
}
