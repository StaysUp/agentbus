//go:build integration

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A Direct turn waits for no one, on a separate runner too, whether the person
// forbids a command or not. In 0.7.2's code its gateway held "$M/agentbus
// version", a name known only at run time, for a person (seen 2026-12-24,
// under the default rules).
func TestXProcDirectTurnHoldsNothing(t *testing.T) {
	t.Parallel()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"msg_1","type":"message","role":"assistant","model":"claude-x",`+
			`"content":[{"type":"text","text":"ok"},{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"$M/agentbus version"}}],`+
			`"stop_reason":"tool_use","usage":{"input_tokens":5,"output_tokens":1}}`)
	}))
	defer upstream.Close()
	x := startServerUpstream(t, upstream.URL, "claude")
	x.setAgentEnv("ABTEST_FAKE_CALL=1") // the agent makes one model call
	x.addRunner("far", t.TempDir())
	fs := x.folders()

	for _, forbid := range [][]string{{}, {"git push"}} {
		if code, b := putRules(t, x, map[string]any{"forbid": forbid}); code != 200 {
			t.Fatalf("set forbid %v: %d %s", forbid, code, b)
		}
		code, st := x.startTurnX(map[string]any{"agent": "claude", "folder_ref": fs[0].Ref,
			"machine": fs[0].Machine, "prompt": "do a thing", "mode": "direct"})
		if code/100 != 2 || st.Session == "" {
			t.Fatalf("POST /api/v0/turns: %d %+v", code, st)
		}
		x.waitTurnEnd(st.Turn, "completed")
		_, raw := x.get("/api/v0/sessions/" + st.Session + "/events?limit=200")
		events := string(raw)
		if !strings.Contains(events, `"kind":"tool.requested"`) {
			t.Errorf("forbid %v: the record holds no call of the command", forbid)
		}
		if strings.Contains(events, `"kind":"approval.requested"`) {
			t.Errorf("forbid %v: a Direct turn's command is held for a person", forbid)
		}
		// $M may hold "git push": a forbid that could be the command refuses it.
		if got, want := strings.Contains(events, `"kind":"tool.refused"`), len(forbid) > 0; got != want {
			t.Errorf("forbid %v: refused %v, want %v", forbid, got, want)
		}
	}
}

// putRules replaces the person's rules on control with p.
func putRules(t *testing.T, x *xproc, p map[string]any) (int, string) {
	t.Helper()
	body, _ := json.Marshal(p)
	req, _ := http.NewRequest("PUT", x.base+"/api/v0/settings/permissions", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+x.tok)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("If-Match", "*") // replace whatever is there
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}
