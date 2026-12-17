//go:build integration

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/staysup/agentbus/event"
)

// A Copy turn's agent that reads a refusal of the system gets its wall's hint
// on its next model call, across real processes: control, and a runner of its
// own whose gateway's replay reads the tool result, whose engine built the
// hint from the turn's wall, and which gives it as a note of its own. The
// fake vendor gets it once, on the call that carries the refusal, at the end,
// naming the turn's $TMPDIR (case 1 of 12-15: a write to /tmp) and the turn's
// processes route (case 2: a refused ps); a second refusal later in the turn
// brings no second hint, and every later call keeps the one at its place.
// Control's record holds it as given, in a context.added note.
func TestXProcRefusalBringsTheWallHint(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var calls []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || len(b) == 0 {
			return
		}
		mu.Lock()
		calls = append(calls, string(b))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, streamedReply)
	}))
	t.Cleanup(upstream.Close)
	head := func(p string) string {
		return `{"model":"claude-x","messages":[{"role":"user","content":[{"type":"text","text":"<system-reminder>r</system-reminder>"},{"type":"text","text":"` + p + `"}]},` +
			`{"role":"system","content":[{"type":"text","text":"# Environment\nenv\n\nToday's date is d.","cache_control":{"type":"ephemeral"}}]}`
	}
	tail := `],"tools":[{"name":"Bash","input_schema":{}}],"stream":true}`
	step := func(id, out string) string {
		return `,{"role":"assistant","content":[{"type":"tool_use","id":"` + id + `","name":"Bash","input":{"command":"x"}}]}` +
			`,{"role":"user","content":[{"type":"tool_result","tool_use_id":"` + id + `","content":` + quoteJSON(out) + `,"is_error":true}]}`
	}
	tmpRefused := step("t1", "/bin/sh: /tmp/gate.95226: Operation not permitted")
	psRefused := step("t2", "zsh: operation not permitted: ps")
	after := "[" + head("one") + tmpRefused + tail + "," + head("one") + tmpRefused + psRefused + tail + "," +
		head("one") + tmpRefused + psRefused + step("t3", "a.go") + tail + "]"

	x := startServerEnv(t, []string{"AGENTBUS_TEST_UPSTREAM=" + upstream.URL}, "claude")
	x.setAgentEnv("ABTEST_FAKE_BODY="+head("@PROMPT@")+tail, "ABTEST_FAKE_CALL_AFTER="+after, "ABTEST_FAKE_AFTER_PROMPT=one")
	x.addRunner("far", t.TempDir())
	fs := x.folders()
	code, st := x.startTurnX(map[string]any{"agent": "claude", "folder_ref": fs[0].Ref, "machine": fs[0].Machine,
		"prompt": "one", "isolate": true})
	if code/100 != 2 || st.Session == "" || st.Turn == "" {
		t.Fatalf("POST /api/v0/turns: %d %+v", code, st)
	}
	waitFor(t, "the turn ended", func() bool { return x.turnState(st.Turn) == "completed" })

	mu.Lock()
	got := append([]string{}, calls...)
	mu.Unlock()
	if len(got) != 4 {
		t.Fatalf("the vendor got %d calls, want 4", len(got))
	}
	const mark = "If it was this turn's wall"
	if strings.Contains(got[0], mark) {
		t.Fatal("the first call, before any refusal, carried the hint")
	}
	for i, c := range got[1:] {
		if n := strings.Count(c, mark); n != 1 {
			t.Fatalf("call %d carries the hint %d times, want once", i+1, n)
		}
	}
	msgs := conversationX(t, got[1], "messages")
	var last struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal([]byte(msgs[len(msgs)-1]), &last); err != nil || len(last.Content) != 1 ||
		!strings.HasPrefix(last.Content[0].Text, event.NotePrefix) {
		t.Fatalf("the refused call does not end with AgentBus's note: %s", msgs[len(msgs)-1])
	}
	hint := last.Content[0].Text
	for _, want := range []string{"Operation not permitted", "- Writes:", "$TMPDIR, which is /", `mktemp "$TMPDIR/x.XXXXXX"`,
		"GET /api/v0/turns/" + st.Turn + "/processes", "an agent that can see them"} {
		if !strings.Contains(hint, want) {
			t.Errorf("the hint does not hold %q:\n%s", want, hint)
		}
	}
	waitFor(t, "the hint on control's record", func() bool {
		code, b := x.get("/api/v0/sessions/" + st.Session + "/events")
		var page struct {
			Events []event.Event `json:"events"`
		}
		if code != 200 || json.Unmarshal(b, &page) != nil {
			t.Fatalf("GET events: %d", code)
		}
		for _, e := range page.Events {
			if e.Kind != event.ContextAdded {
				continue
			}
			for _, a := range e.Added {
				if a.Kind == event.AddedNote && strings.Contains(a.Text, mark) {
					return true
				}
			}
		}
		return false
	})
}
