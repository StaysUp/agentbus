package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
)

// A working turn with a call held for a person reads waiting-for-approval on
// every route that shows its state: the turn, its diff and its record. Codex
// review, 0.6.14: /diff and /record read working, since they built the state
// without the held calls the turn's own route adds.
func TestHeldCallShowsOnTheTurnItsDiffAndItsRecord(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	e.q.ReadAppliedWith(e.store.Applied) // as control wires it: /diff reads the apply state
	sess := e.newSession(t, "/tmp", true)
	resp, raw := do(t, e.req(t, "POST", "/api/v0/turns", strings.NewReader(`{"session":"`+sess+`","agent":"claude","prompt":"hi"}`)))
	var st Started
	if resp.StatusCode != http.StatusAccepted || json.Unmarshal([]byte(raw), &st) != nil {
		t.Fatalf("POST /turns: %d %s", resp.StatusCode, raw)
	}
	// The turn works (its turn.started is stored, its job has not ended), and
	// a call of it waits for a person.
	now := time.Now().UTC()
	for _, ev := range []event.Event{
		{ID: "evt_hv_1", Kind: event.TurnStarted, Time: now, Session: sess, Turn: st.Turn, Text: "hi", Harness: "claude"},
		{ID: "evt_hv_2", Kind: event.ApprovalRequested, Time: now, Session: sess, Turn: st.Turn, Approval: "ap_hv"},
	} {
		if _, _, err := e.store.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
	state := func(path string) string {
		t.Helper()
		// /turns/{id} nests the turn; /diff and /record carry state at the top.
		var out map[string]json.RawMessage
		resp, body := do(t, e.req(t, "GET", path, nil))
		if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &out) != nil {
			t.Fatalf("%s: %d %s", path, resp.StatusCode, body)
		}
		src := out
		if _, nested := out["state"]; !nested {
			if err := json.Unmarshal(out["turn"], &src); err != nil {
				t.Fatalf("%s: %s", path, body)
			}
		}
		var state string
		if err := json.Unmarshal(src["state"], &state); err != nil {
			t.Fatalf("%s: %s", path, body)
		}
		return state
	}
	for _, path := range []string{"/api/v0/turns/" + st.Turn, "/api/v0/turns/" + st.Turn + "/diff", "/api/v0/turns/" + st.Turn + "/record"} {
		if got := state(path); got != "waiting-for-approval" {
			t.Errorf("%s reads %q, want waiting-for-approval", path, got)
		}
	}
	// Once the call is answered, all three read working again.
	if _, _, err := e.store.Append(event.Event{ID: "evt_hv_3", Kind: event.ApprovalDecided, Time: now, Session: sess, Turn: st.Turn, Approval: "ap_hv", Text: "allowed"}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v0/turns/" + st.Turn, "/api/v0/turns/" + st.Turn + "/diff", "/api/v0/turns/" + st.Turn + "/record"} {
		if got := state(path); got != "working" {
			t.Errorf("after the answer, %s reads %q, want working", path, got)
		}
	}
}
