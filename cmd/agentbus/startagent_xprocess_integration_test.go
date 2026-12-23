//go:build integration

package main

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

// start_agent across processes (control and a separate runner): a Direct
// lead starts a Copy worker in one tool call. The worker runs in a new copy
// of the lead's folder (not the lead's workspace, and not a fork of it), and
// its result comes back to the lead's session as a later turn, because the
// lead's turn opened the worker's session inside the call.
func TestXProcStartAgentRunsInANewCopyAndReportsBack(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	x := startServer(t, "claude")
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
	out := filepath.Join(t.TempDir(), "mcp-out")
	call, _ := json.Marshal(map[string]any{"name": "start_agent", "arguments": map[string]any{"agent": worker, "prompt": "do the work"}})
	x.setAgentEnv("ABTEST_FAKE_MCP_PROMPT=ask someone", "ABTEST_FAKE_MCP="+string(call), "ABTEST_FAKE_MCP_OUT="+out,
		`ABTEST_FAKE_STDOUT={"type":"result","subtype":"success","result":"done","session_id":"start-agent"}`)
	x.addRunner("far", folder)
	waitWallReport(t, x, "far")
	fs := x.folders()
	code, st := x.startTurnX(map[string]any{"agent": lead, "folder_ref": fs[0].Ref, "machine": fs[0].Machine, "prompt": "ask someone", "isolate": false})
	if code/100 != 2 {
		t.Fatalf("the lead's turn: %d %+v", code, st)
	}
	turn, session, ws := askedWork(t, out)
	if session == st.Session {
		t.Fatal("start_agent ran in the lead's own session")
	}
	if w := x.askedWS(ws); w.Mode != "copy" || w.Asked || w.From != nil {
		t.Fatalf("the started agent's workspace: %+v, want a new copy of the folder", w)
	}
	x.waitTurnEnd(turn, "completed")
	// Counted once the result turn has ended: a turn a runner has taken but
	// not yet started can be missing from one read of the list.
	waitFor(t, "the started agent's result in the lead's session, ended", func() bool {
		got := x.heard(st.Session, turn)
		return len(got) > 0 && got[0].State != "submitted" && got[0].State != "working"
	})
	if got := x.heard(st.Session, turn); len(got) != 1 {
		t.Fatalf("the lead heard the started agent %d times, want once: %+v", len(got), got)
	}
}
