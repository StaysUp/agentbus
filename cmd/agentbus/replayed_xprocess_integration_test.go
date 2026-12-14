//go:build integration

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
)

// A relayed continuation turn's calls say how much history was resent, across
// processes: control and a separate runner, opencode on control's OpenRouter
// key, so every call goes through control's relay. The runner's gateway puts
// the first turn in front of the second turn's call; control's relay records
// that call, and its model.requested says how many messages were put there.
// Before, the relay had no count, and every relayed call read 0 (#43).
func TestXProcRelayedTurnRecordsReplayed(t *testing.T) {
	t.Setenv("AB_TEST_OR_KEY", "test-key-value-replayed")
	folder := t.TempDir()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, opencodeStreamedReply)
	}))
	t.Cleanup(upstream.Close)
	x := startServerEnv(t, []string{"AGENTBUS_TEST_OPENROUTER_UPSTREAM=" + upstream.URL})
	code, raw := x.post("/api/v0/agents", map[string]any{"mode": "direct", "name": "GLM", "harness": "opencode",
		"access": "openrouter", "model": "z-ai/glm-5.3-flash", "key_env": "AB_TEST_OR_KEY"})
	var ag struct {
		ID string `json:"id"`
	}
	if code != http.StatusCreated || json.Unmarshal(raw, &ag) != nil || ag.ID == "" {
		t.Fatalf("create the opencode agent: %d %s", code, raw)
	}
	x.setAgentEnv("ABTEST_FAKE_OPENCODE_BODY=" + freshOpencodeBody("@PROMPT@"))
	x.addRunner("far", folder)
	f := x.folders()[0]

	var turns []string
	session := ""
	for _, p := range []string{"turn one", "turn two"} {
		body := map[string]any{"agent": ag.ID, "prompt": p}
		if session == "" {
			body["folder_ref"], body["machine"], body["isolate"] = f.Ref, f.Machine, false
		} else {
			body["session"] = session
		}
		code, st := x.startTurnX(body)
		if code/100 != 2 || st.Turn == "" {
			t.Fatalf("%s: %d %+v", p, code, st)
		}
		session = st.Session
		turns = append(turns, st.Turn)
		waitFor(t, p+" to end", func() bool {
			var v struct {
				Turn struct {
					State string `json:"state"`
				} `json:"turn"`
			}
			code, b := x.get("/api/v0/turns/" + st.Turn)
			return code == 200 && json.Unmarshal(b, &v) == nil &&
				(v.Turn.State == "completed" || v.Turn.State == "failed" || v.Turn.State == "canceled")
		})
		if _, b := x.get("/api/v0/turns/" + st.Turn); !strings.Contains(string(b), `"state":"completed"`) {
			t.Fatalf("%s did not finish: %s", p, b)
		}
	}

	code, b := x.get("/api/v0/sessions/" + session + "/events")
	if code != 200 {
		t.Fatalf("GET events: %d", code)
	}
	var page struct {
		Events []event.Event `json:"events"`
	}
	if err := json.Unmarshal(b, &page); err != nil {
		t.Fatalf("events: %v", err)
	}
	replayed := map[string][]int{}
	for _, e := range page.Events {
		if e.Kind == event.ModelRequested && !e.Probe {
			replayed[e.Turn] = append(replayed[e.Turn], e.Replayed)
		}
	}
	first, second := replayed[turns[0]], replayed[turns[1]]
	if len(first) == 0 || len(second) == 0 {
		t.Fatalf("model.requested by turn %v, want calls of both turns %v", replayed, turns)
	}
	for _, n := range first {
		if n != 0 {
			t.Errorf("the first turn's call replayed %d, want 0: it has no history", n)
		}
	}
	for _, n := range second {
		if n <= 0 {
			t.Errorf("the second turn's call replayed %d, want the first turn's messages", n)
		}
	}
}
