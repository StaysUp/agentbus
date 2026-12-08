package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// listed is GET /api/v0/sessions as control's API answers it, by session.
func listed(t *testing.T, e *env) map[string]Session {
	t.Helper()
	resp, out := do(t, e.req(t, "GET", "/api/v0/sessions", nil))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sessions: %d %s", resp.StatusCode, out)
	}
	var snap Snapshot
	if err := json.Unmarshal([]byte(out), &snap); err != nil {
		t.Fatal(err)
	}
	rows := map[string]Session{}
	for _, s := range snap.Sessions {
		rows[s.ID] = s
	}
	return rows
}

// one is GET /api/v0/sessions/{id}'s session.
func one(t *testing.T, e *env, id string) Session {
	t.Helper()
	resp, out := do(t, e.req(t, "GET", "/api/v0/sessions/"+id, nil))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("session %s: %d %s", id, resp.StatusCode, out)
	}
	var got OneSession
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	return got.Session
}

// The session views show the status control's queue holds now, with its
// number, as GET /api/v0/sessions/{id}/status does: a status the record has
// not caught up with yet shows all the same, and a session with none shows
// none.
func TestSessionViewsShowTheQueuesStatus(t *testing.T) {
	f := statusEnv(t)
	e := f.env
	code, set, out := setStatus(t, e, token, "s_asker", "answered")
	if code != http.StatusOK {
		t.Fatalf("set: %d %s", code, out)
	}
	check := func(what string, want event.SessionStatus, seq int64) {
		t.Helper()
		row, ok := listed(t, e)["s_asker"]
		if !ok {
			t.Fatalf("%s: s_asker not listed", what)
		}
		if row.Status != want || row.StatusSeq != seq {
			t.Errorf("%s: listed %q at %d, want %q at %d", what, row.Status, row.StatusSeq, want, seq)
		}
		if got := one(t, e, "s_asker"); got.Status != want || got.StatusSeq != seq {
			t.Errorf("%s: GET one %q at %d, want %q at %d", what, got.Status, got.StatusSeq, want, seq)
		}
	}
	check("recorded", event.StatusAnswered, set.Seq)

	// A change the queue holds and has not recorded yet: the views read the
	// queue, so they show it, with a higher number than the recorded one.
	now, changed, err := f.q.SetStatus(queue.DefaultTeam, "s_asker", "", "rejected", &queue.By{Kind: event.ByPerson}, queue.AnyStatus)
	if err != nil || !changed || now.N <= set.Seq {
		t.Fatalf("queue set: %+v %v %v", now, changed, err)
	}
	if status, _, _, err := e.store.SessionStatus("s_asker"); err != nil || status != event.StatusAnswered {
		t.Fatalf("the record already has %q (%v); this test needs it behind", status, err)
	}
	check("not recorded yet", event.StatusRejected, now.N)

	// Once recorded, the event carries the same number as the views.
	if err := f.q.DrainStatuses(); err != nil {
		t.Fatal(err)
	}
	if _, _, seq, err := e.store.SessionStatus("s_asker"); err != nil || seq == 0 {
		t.Fatalf("not recorded: %v", err)
	}
	ev := latestStatusEvent(t, e, "s_asker")
	if ev.StatusSeq != now.N || ev.SessionStatus != event.StatusRejected {
		t.Errorf("session.status_changed %q at status_seq %d, want rejected at %d", ev.SessionStatus, ev.StatusSeq, now.N)
	}

	// A session the queue holds no status of shows none, and no number.
	for id, row := range listed(t, e) {
		st, err := f.q.SessionStatus(queue.DefaultTeam, id)
		if err != nil {
			t.Fatal(err)
		}
		if row.Status != event.SessionStatus(st.Status) || row.StatusSeq != st.N {
			t.Errorf("%s: listed %q at %d, queue %q at %d", id, row.Status, row.StatusSeq, st.Status, st.N)
		}
	}
}

// latestStatusEvent is the session's latest session.status_changed.
func latestStatusEvent(t *testing.T, e *env, session string) event.Event {
	t.Helper()
	recs, err := e.store.After(0, store.Filter{Session: session, Only: true, Kinds: []string{string(event.SessionStatusChanged)}}, 100)
	if err != nil || len(recs) == 0 {
		t.Fatalf("record: %v %d", err, len(recs))
	}
	var ev event.Event
	if err := json.Unmarshal(recs[len(recs)-1].Data, &ev); err != nil {
		t.Fatal(err)
	}
	return ev
}
