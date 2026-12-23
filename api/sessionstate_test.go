package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
)

// A session's state is its latest turn's, read when the session is read, on
// the list and on the single session alike: a session stores none. A held
// call shows as waiting-for-approval only while its turn works, and a stop
// shows as canceled at once.
func TestSessionShowsItsLatestTurnsState(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	sess := e.newSession(t, "/tmp", true)
	resp, raw := do(t, e.req(t, "POST", "/api/v0/turns", strings.NewReader(`{"session":"`+sess+`","agent":"claude","prompt":"hi"}`)))
	var st Started
	if resp.StatusCode != http.StatusAccepted || json.Unmarshal([]byte(raw), &st) != nil {
		t.Fatalf("POST /turns: %d %s", resp.StatusCode, raw)
	}
	state := func() (list, one string) {
		t.Helper()
		var snap Snapshot
		if code := getJSON(t, e, "/api/v0/sessions", &snap); code != 200 || len(snap.Sessions) != 1 {
			t.Fatalf("list: %d %+v", code, snap.Sessions)
		}
		var o OneSession
		if code := getJSON(t, e, "/api/v0/sessions/"+sess, &o); code != 200 {
			t.Fatalf("get: %d", code)
		}
		return snap.Sessions[0].State, o.Session.State
	}
	if l, o := state(); l != "submitted" || o != "submitted" {
		t.Fatalf("a queued turn's session reads %q and %q, want submitted", l, o)
	}
	// A held call of a turn that has not started changes nothing: only a
	// working turn waits for approval.
	if _, _, err := e.store.Append(event.Event{ID: "ar_1", Kind: event.ApprovalRequested, Session: sess, Turn: st.Turn, Approval: "ap_1"}); err != nil {
		t.Fatal(err)
	}
	if l, _ := state(); l != "submitted" {
		t.Fatalf("a queued turn with a held call reads %q, want submitted", l)
	}
	if resp, raw := do(t, e.req(t, "POST", "/api/v0/turns/"+st.Turn+"/stop", nil)); resp.StatusCode != http.StatusAccepted {
		t.Fatalf("stop: %d %s", resp.StatusCode, raw)
	}
	if l, o := state(); l != "canceled" || o != "canceled" {
		t.Fatalf("a stopped turn's session reads %q and %q, want canceled", l, o)
	}
}
