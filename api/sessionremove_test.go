package api

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/store"
)

// removeRig is a session with a session its turn opened below it, each with a
// turn that waits, one beside them, and the tokens of turns in all three.
func removeRig(t *testing.T) (e *env, root, kid, beside string, turns map[string]string) {
	t.Helper()
	e = newJobsEnv(t)
	ref, machine := e.folderRef(t, "/tmp")
	ws := e.makeWorkspace(t, ref, machine, false)
	root, beside = e.makeSession(t, ws), e.makeSession(t, ws)
	grants := map[string]run.Grant{}
	grant := func(tok, session string) {
		grants[tok] = run.Grant{Session: session, Turn: "t_" + tok, Root: root, Policy: policy.Of(policy.Direct)}
	}
	grant("in_root", root)
	e.api.cfg.RunnerTokens = fakeTurns(e.store, grants)
	code, raw := callAs(t, e, "in_root", "POST", "/api/v0/sessions", `{"title":"the kid"}`)
	var made CreateSessionResponse
	if code != 201 || json.Unmarshal([]byte(raw), &made) != nil {
		t.Fatalf("a turn opens a session: %d %s", code, raw)
	}
	kid = made.Session
	grant("in_kid", kid)
	grant("in_beside", beside)
	turns = map[string]string{}
	for _, s := range []string{root, kid, beside} {
		code, raw := callAs(t, e, token, "POST", "/api/v0/turns", `{"session":"`+s+`","agent":"claude","prompt":"hi"}`)
		var st Started
		if code != 202 || json.Unmarshal([]byte(raw), &st) != nil {
			t.Fatalf("a turn: %d %s", code, raw)
		}
		turns[s] = st.Turn
	}
	return e, root, kid, beside, turns
}

func removed(t *testing.T, code int, raw string) []string {
	t.Helper()
	var out RemovedSessions
	if code != 200 || json.Unmarshal([]byte(raw), &out) != nil || out.Stopped == nil {
		t.Fatalf("remove: %d %s", code, raw)
	}
	return out.Removed
}

// A removal is told first and then done: the session and the one below it
// leave the list, their turns are withdrawn, no turn goes in, and the record
// answers as before. Sent again it answers the same and does nothing.
func TestRemoveSession(t *testing.T) {
	t.Parallel()
	e, root, kid, beside, turns := removeRig(t)
	var made SessionMade
	if code := getJSON(t, e, "/api/v0/sessions/"+root+"/made", &made); code != 200 {
		t.Fatalf("made: %d", code)
	}
	if len(made.Sessions) != 1 || made.Sessions[0] != (MadeSession{kid, "the kid"}) || len(made.Queued) != 2 || len(made.Running) != 0 ||
		len(made.Ons) != 1 || len(made.Runners) != 0 || made.Removed != nil || made.Hidden != 0 {
		t.Errorf("made: %+v, want the kid, 2 queued turns and the on that reports to the root", made)
	}
	last := e.store.Last()
	code, raw := callAs(t, e, token, "DELETE", "/api/v0/sessions/"+root, "")
	if got := removed(t, code, raw); !slices.Equal(got, []string{root, kid}) {
		t.Errorf("removed %v, want the root and the kid", got)
	}
	var evs []event.Event
	recs, err := e.store.After(last, store.Filter{}, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		var ev event.Event
		if r.Kind == event.SessionRemoved && json.Unmarshal(r.Data, &ev) == nil {
			evs = append(evs, ev)
		}
	}
	if len(evs) != 2 || evs[0].Session != root || evs[0].RemovedWith != "" || evs[1].RemovedWith != root || evs[1].By == nil || evs[1].By.Kind != event.ByPerson {
		t.Errorf("session.removed: %+v", evs)
	}
	last = e.store.Last()
	if code, again := callAs(t, e, token, "DELETE", "/api/v0/sessions/"+root, ""); code != 200 || again != raw || e.store.Last() != last {
		t.Errorf("sent again: %d %s, want %s and nothing stored", code, again, raw)
	}
	var list Snapshot
	if getJSON(t, e, "/api/v0/sessions", &list); len(list.Sessions) != 1 || list.Sessions[0].ID != beside {
		t.Errorf("the list holds %+v, want the one beside", list.Sessions)
	}
	list = Snapshot{}
	if getJSON(t, e, "/api/v0/sessions?removed=true", &list); len(list.Sessions) != 3 {
		t.Errorf("removed=true lists %d sessions, want 3", len(list.Sessions))
	}
	for _, s := range []string{root, kid} {
		if code, out := callAs(t, e, token, "POST", "/api/v0/turns", `{"session":"`+s+`","agent":"claude","prompt":"more"}`); code != 409 || !strings.Contains(out, queue.SessionRemoved) {
			t.Errorf("a turn into %s: %d %s", s, code, out)
		}
		var one OneSession
		if code := getJSON(t, e, "/api/v0/sessions/"+s, &one); code != 200 || one.Session.Removed == nil || one.Session.Resumable ||
			one.Session.WorkingFolder == nil || one.Session.WorkingFolder.Name != "tmp" || one.Session.Runner == "" {
			t.Errorf("the row of %s: %d %+v", s, code, one.Session)
		}
		var turn OneTurn
		if code := getJSON(t, e, "/api/v0/turns/"+turns[s], &turn); code != 200 || turn.Turn.State != queue.TurnCanceled {
			t.Errorf("its turn: %d %+v", code, turn.Turn)
		}
		for _, p := range []string{"/events", "/made"} {
			if code, out := callAs(t, e, token, "GET", "/api/v0/sessions/"+s+p, ""); code != 200 {
				t.Errorf("GET %s%s: %d %s", s, p, code, out)
			}
		}
		if code, out := callAs(t, e, token, "PATCH", "/api/v0/sessions/"+s, `{"title":"old work"}`); code != 200 {
			t.Errorf("rename a removed session: %d %s", code, out)
		}
	}
	var turn OneTurn
	if getJSON(t, e, "/api/v0/turns/"+turns[beside], &turn); turn.Turn.State != queue.TurnSubmitted {
		t.Errorf("the turn beside is %s", turn.Turn.State)
	}
	// A turn of the removed session that has not heard yet opens nothing.
	last = e.store.Last()
	if code, out := callAs(t, e, "in_root", "POST", "/api/v0/sessions", `{}`); code != 409 || !strings.Contains(out, openerRemoved) || e.store.Last() != last {
		t.Errorf("a removed session's turn opens a session: %d %s", code, out)
	}
	if code, _ := callAs(t, e, token, "DELETE", "/api/v0/sessions/nobody", ""); code != 404 {
		t.Errorf("remove no session: %d", code)
	}
	if code, _ := callAs(t, e, token, "GET", "/api/v0/sessions/nobody/made", ""); code != 404 {
		t.Errorf("made of no session: %d", code)
	}
}

// Policy decides who removes, a turn as a key: never the session a turn runs
// in or one above it, and never past a line that keeps one below.
func TestWhoRemovesASession(t *testing.T) {
	t.Parallel()
	e, root, kid, _, _ := removeRig(t)
	keepsKid := keyWith(t, e, token, "keeps the kid", `"policy":{"forbid":[{"action":"delete","on":"Session::`+kid+`"},{"action":"read","on":"Session::`+kid+`"}]}`)
	noRemove := keyWith(t, e, token, "no removal", `"policy":{"forbid":[{"action":"removeSession"}]}`)
	last := e.store.Last()
	for _, tc := range []struct {
		tok, session, want string
		code               int
	}{
		{"in_root", root, removesItself, http.StatusConflict},
		{"in_kid", kid, removesItself, http.StatusConflict},
		{"in_kid", root, removesItself, http.StatusConflict},
		{noRemove.Key, root, "removeSession", http.StatusForbidden},
		{keepsKid.Key, root, "Session::" + kid, http.StatusForbidden},
	} {
		if code, out := callAs(t, e, tc.tok, "DELETE", "/api/v0/sessions/"+tc.session, ""); code != tc.code || !strings.Contains(out, tc.want) {
			t.Errorf("%s removes %s: %d %s, want %d %q", tc.tok, tc.session, code, out, tc.code, tc.want)
		}
	}
	for _, r := range mustAfter(t, e, last) {
		if r.Kind == event.SessionRemoved {
			t.Errorf("a refused removal stored %s", r.Data)
		}
	}
	code, raw := callAs(t, e, keepsKid.Key, "GET", "/api/v0/sessions/"+root+"/made", "")
	var made SessionMade
	if code != 200 || json.Unmarshal([]byte(raw), &made) != nil || made.Hidden != 1 || len(made.Sessions) != 0 || len(made.Queued) != 1 || strings.Contains(raw, kid) {
		t.Errorf("made for a key that may not read the kid: %d %s", code, raw)
	}
	code, raw = callAs(t, e, "in_beside", "DELETE", "/api/v0/sessions/"+root, "")
	if got := removed(t, code, raw); len(got) != 2 {
		t.Errorf("a turn whose key allows it removed %v", got)
	}
}

func mustAfter(t *testing.T, e *env, seq int64) []store.Record {
	t.Helper()
	recs, err := e.store.After(seq, store.Filter{}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	return recs
}
