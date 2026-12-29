package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
)

// whyRow is what a session says of its next turn.
type whyRow struct {
	ID        string  `json:"id"`
	Resumable bool    `json:"resumable"`
	Why       *string `json:"why"`
}

// nextTurnOf reads session from the list and alone, which must agree.
func nextTurnOf(t *testing.T, e *env, session string) whyRow {
	t.Helper()
	var one struct{ Session whyRow }
	var list struct{ Sessions []whyRow }
	if code := getJSON(t, e, "/api/v0/sessions/"+session, &one); code != http.StatusOK {
		t.Fatalf("GET the session %s: %d", session, code)
	}
	if code := getJSON(t, e, "/api/v0/sessions?archived=true", &list); code != http.StatusOK {
		t.Fatalf("GET the sessions: %d", code)
	}
	for _, s := range list.Sessions {
		if s.ID != session {
			continue
		}
		a, _ := json.Marshal(s)
		if b, _ := json.Marshal(one.Session); string(a) != string(b) {
			t.Errorf("the list says %s, the session alone %s", a, b)
		}
		return one.Session
	}
	t.Fatalf("the list has no session %s", session)
	return whyRow{}
}

// saysWhy checks that session says it takes no more turns, in the words want.
func saysWhy(t *testing.T, e *env, session, want string) {
	t.Helper()
	got := nextTurnOf(t, e, session)
	if got.Resumable || got.Why == nil || *got.Why != want {
		why := "no why"
		if got.Why != nil {
			why = *got.Why
		}
		t.Errorf("the session: resumable %v, %q, want false, %q", got.Resumable, why, want)
	}
	if len(want) > event.ErrorLineMax {
		t.Errorf("%d bytes: %q", len(want), want)
	}
}

// refusedWith sends session a turn, and answers the words it is refused with.
func refusedWith(t *testing.T, e *env, session string) string {
	t.Helper()
	resp, raw := do(t, e.req(t, "POST", "/api/v0/turns", strings.NewReader(fmt.Sprintf(`{"session":%q,"agent":"claude","prompt":"go on"}`, session))))
	var no struct{ Error string }
	if resp.StatusCode < 400 || json.Unmarshal([]byte(raw), &no) != nil || no.Error == "" {
		t.Fatalf("a turn of %s: %d %s, want it refused", session, resp.StatusCode, raw)
	}
	return no.Error
}

// A session whose folder's check was refused says so, in the words its turns end
// with, and one still being checked says nothing.
func TestSessionWhyItsFolderWasRefused(t *testing.T) {
	t.Parallel()
	e, c := pendingEnv(t)
	session, st := sessionAndTurn(t, e, c.Workspace)
	if got := nextTurnOf(t, e, session); got.Why != nil {
		t.Errorf("while its folder is checked: %q", *got.Why)
	}
	endCheck(t, e, c, queue.Finish{Status: queue.Failed, Reason: queue.ReasonSetup,
		Result: json.RawMessage(`{"refused":"the folder does not exist on the chosen machine","status":400}`)})
	j, err := e.q.JobByTurn(queue.DefaultTeam, st.Turn)
	if err != nil {
		t.Fatal(err)
	}
	res, _ := queue.ReadResult(j.Result)
	const want = "this session's folder cannot be used, so the session takes no turns: the folder does not exist on the chosen machine. Start a new session"
	if res.Refused != want {
		t.Errorf("its turn ended with %q, want %q", res.Refused, want)
	}
	saysWhy(t, e, session, want)
}

// What the record alone says: a session first seen from a terminal with no resume
// id, one the record puts in no workspace, and one that worked in a copy. A
// session that goes on says nothing.
func TestSessionWhyFromTheRecord(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	folder := t.TempDir()
	ref, machine := e.folderRef(t, folder)
	seedWorkspaceOn(t, e.store, "goes_on", folder, ref, machine, false)
	seedWorkspaceOn(t, e.store, "in_a_copy", folder, ref, machine, true)
	now, no, code := time.Now().UTC(), false, 0
	for _, ev := range []event.Event{
		{ID: "wc_term", Kind: event.WorkspaceCreated, Time: now, Workspace: "term", Folder: folder, FolderRef: ref, Machine: machine, Sandbox: &no},
		{ID: "evt_1", Kind: event.RunStarted, Time: now, Session: "term", Hold: "hold_1", Harness: "claude", Folder: folder, FolderRef: ref},
		{ID: "evt_2", Kind: event.RunStarted, Time: now, Session: "nowhere", Turn: "t_n", Hold: "hold_2", Harness: "claude", Folder: folder},
		{ID: "evt_3", Kind: event.TurnStarted, Time: now, Session: "nowhere", Turn: "t_n", Harness: "claude", Folder: folder, Text: "hi"},
		{ID: "evt_4", Kind: event.RunEnded, Time: now, Session: "nowhere", Turn: "t_n", Hold: "hold_2", ExitCode: &code, ResumeID: "r-1"},
	} {
		if _, _, err := e.store.Append(ev); err != nil {
			t.Fatal(err)
		}
	}
	// A run that holds the session open may still give a resume id.
	if got := nextTurnOf(t, e, "term"); got.Resumable || got.Why != nil {
		t.Errorf("while its run is open: %+v", got)
	}
	if _, _, err := e.store.Append(event.Event{ID: "evt_5", Kind: event.RunEnded, Time: now, Session: "term", Hold: "hold_1", ExitCode: &code}); err != nil {
		t.Fatal(err)
	}
	saysWhy(t, e, "term", run.NotMade)
	saysWhy(t, e, "in_a_copy", queue.CopySessionRetired)
	saysWhy(t, e, "nowhere", refusedWith(t, e, "nowhere"))
	if got := refusedWith(t, e, "in_a_copy"); got != queue.CopySessionRetired {
		t.Errorf("a turn in the copy: %q", got)
	}
	if got := nextTurnOf(t, e, "goes_on"); !got.Resumable || got.Why != nil {
		t.Errorf("a session that goes on: %+v", got)
	}
}

// A session whose agent is no saved agent any more, one from before 0.7.6.
func TestSessionWhyItsAgentIsNoSavedAgent(t *testing.T) {
	t.Parallel()
	x := newTimerEnv(t)
	old := x.newSession(t, t.TempDir(), false)
	if _, err := x.store.SetSessionAgent(ids.SessionID(old), "opencode", "opencode", x.at); err != nil {
		t.Fatal(err)
	}
	saysWhy(t, x.env, old, sessionAgentGone)
}

// One session whose folder check cannot be read never fails the list: its row says
// no why, every other session says its own.
func TestSessionListHoldsWithOneFolderCheckUnread(t *testing.T) {
	t.Parallel()
	e, c := pendingEnv(t)
	broken, _ := sessionAndTurn(t, e, c.Workspace)
	now := time.Now().UTC()
	if _, _, err := e.store.Append(event.Event{ID: "evt_1", Kind: event.TurnStarted, Time: now, Session: "nowhere", Turn: "t_n", Harness: "claude", Folder: "/x", Text: "hi"}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+e.jobsDB+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	res, err := db.Exec(`UPDATE jobs SET spec = json_set(spec, '$.make_workspace', 5) WHERE id = ? AND json_extract(spec, '$.make_workspace') IS NOT NULL`, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		t.Fatalf("%d checks changed, want 1", n)
	}
	if got := nextTurnOf(t, e, broken); got.Why != nil {
		t.Errorf("the session whose check cannot be read says %q, want no why", *got.Why)
	}
	saysWhy(t, e, "nowhere", sessionNoPlace)
}

// Sessions the record holds no place of are read together, never one by one: 2,000
// from older releases took the list from 10 ms to 156 ms (2026-12-29). Not parallel:
// it counts allocations.
func TestSessionsWithNoPlaceAreReadTogether(t *testing.T) {
	e, _ := pendingEnv(t)
	allocs := func(n int) float64 {
		return testing.AllocsPerRun(5, func() {
			var rows []*Session
			for i := range n {
				s := &Session{}
				s.ID, s.Workspace = fmt.Sprintf("old%d", i), fmt.Sprintf("old%d", i)
				if i%2 == 1 {
					s.Workspace = fmt.Sprintf("ws_%016x", i)
				}
				rows = append(rows, s)
			}
			if err := e.api.sessionWhys(nil, rows); err != nil {
				t.Fatal(err)
			}
			if rows[n-1].Why != sessionNoPlace {
				t.Fatalf("why %q, want %q", rows[n-1].Why, sessionNoPlace)
			}
		})
	}
	// Read alone, each took 88; together, 10.
	if each := (allocs(402) - allocs(2)) / 400; each > 40 {
		t.Errorf("%.0f allocations for each session more: it is read alone", each)
	}
}
