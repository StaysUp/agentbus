//go:build integration

package api

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// A turn token reads any turn its key may by the turn id alone, as the person
// does, in its request tree or not. One named with a session it is not of is
// not found.
func TestTurnTokenReadsTreeTurnsByID(t *testing.T) {
	t.Parallel()
	e, dir := askEnv(t)
	psess := e.newSession(t, t.TempDir(), true)
	p := startTurn(t, e, `{"session":"`+psess+`","agent":"claude","prompt":"parent"}`)
	ptok := tokenOf(t, dir, "parent")
	c := ask(t, e, ptok, `{"agent":"claude","prompt":"child"}`)
	// A separate tree: a turn the person started in its own workspace, so it runs
	// beside the child.
	qsess := e.newSession(t, t.TempDir(), true)
	q := startTurn(t, e, `{"session":"`+qsess+`","agent":"claude","prompt":"outside"}`)
	tokenOf(t, dir, "outside")
	// The asked child runs after the asker's turn ends (the workspace lane). Its
	// own token reads the parent's turns by id, and those of another
	// tree, and gets 404 for an unknown id.
	release(dir, "parent")
	ctok := tokenOf(t, dir, "child")
	for _, tc := range []struct {
		path string
		want int
	}{
		{"/api/v0/turns/" + p.Turn, 200},
		{"/api/v0/turns/" + p.Turn + "/diff", 200},
		{"/api/v0/turns/" + q.Turn, 200},
		{"/api/v0/turns/" + q.Turn + "/diff", 200},
		{"/api/v0/turns/" + p.Turn + "?session=" + q.Session, 404},
		{"/api/v0/turns/t_0000000000000000", 404},
	} {
		if code, out := as(t, e, ctok, "GET", tc.path, ""); code != tc.want {
			t.Errorf("child GET %s: %d %s, want %d", tc.path, code, out, tc.want)
		}
	}
	// The child's own turn, read by id from the record, names who asked it.
	if code, out := as(t, e, ctok, "GET", "/api/v0/turns/"+c.Turn, ""); code != 200 {
		t.Errorf("the child reads its own turn: %d %s", code, out)
	} else {
		var one OneTurn
		if json.Unmarshal([]byte(out), &one) != nil || one.Turn.Session != c.Session || one.Turn.Origin == nil || one.Turn.Origin.Turn != p.Turn {
			t.Errorf("the child's own turn: %s", out)
		}
	}
	release(dir, "child")
	release(dir, "outside")
}

// A turn token's search leaves out its own turn, so the search call itself is
// never a hit. The main token's search finds every turn.
func TestSearchLeavesOutTheSearchingTurn(t *testing.T) {
	t.Parallel()
	e, dir := childEnv(t)
	sess := e.newSession(t, t.TempDir(), true)
	s := startTurn(t, e, `{"session":"`+sess+`","agent":"claude","prompt":"the first needle"}`)
	tok := childToken(t, dir, 0)
	appendAll(t, e.store, event.Event{ID: "prev", Kind: event.TurnStarted, Time: time.Now().UTC(), Session: s.Session, Turn: "t_prev", Text: "an older needle"})
	turns := func(tok string) []string {
		t.Helper()
		code, out := as(t, e, tok, "GET", "/api/v0/sessions/"+s.Session+"/search?q=needle", "")
		var res store.SearchResult
		if code != 200 || json.Unmarshal([]byte(out), &res) != nil {
			t.Fatalf("search: %d %s", code, out)
		}
		var got []string
		for _, h := range res.Hits {
			got = append(got, h.Turn)
		}
		return got
	}
	if got := turns(tok); len(got) != 1 || got[0] != "t_prev" {
		t.Errorf("the turn token's search: %v, want t_prev only", got)
	}
	got := turns(token)
	if len(got) != 2 || !strings.Contains(strings.Join(got, " "), s.Turn) {
		t.Errorf("the main token's search: %v, want both turns", got)
	}
}

// B15: TestReviewIsATurn retired with the review route and kind. Review is now
// a default app (review_turn), exercised end to end by TestReviewTurnAppDelivers
// in asked_integration_test.go; a review turn shows as an ordinary turn with no
// verdict or findings field on it.

// Removing a session stops its running turn, and the turn is stopped before the
// machine takes its files.
func TestRemoveSessionStopsItsTurn(t *testing.T) {
	t.Parallel()
	e, dir := askEnv(t)
	ref, machine := e.folderRef(t, t.TempDir())
	ws := e.makeWorkspace(t, ref, machine, true)
	sess := e.makeSession(t, ws)
	s := startTurn(t, e, `{"session":"`+sess+`","agent":"claude","prompt":"hold"}`)
	tokenOf(t, dir, "hold")
	var made SessionMade
	if code := getJSON(t, e, "/api/v0/sessions/"+sess+"/made", &made); code != 200 || len(made.Running) != 1 || made.Running[0].Turn != s.Turn ||
		len(made.Runners) != 1 || made.Runners[0].ID != machine {
		t.Fatalf("made while a turn runs: %d %+v", code, made)
	}
	if code, out := as(t, e, token, "DELETE", "/api/v0/sessions/"+sess, ""); code != 200 || !strings.Contains(out, `"stopped":["`+s.Turn+`"]`) {
		t.Fatalf("remove while a turn runs: %d %s", code, out)
	}
	waitEnded(t, e, s.Turn)
	var one OneTurn
	if code := getJSON(t, e, "/api/v0/turns/"+s.Turn, &one); code != 200 || one.Turn.State != queue.TurnCanceled {
		t.Errorf("the turn after its session's removal: %d %+v", code, one.Turn)
	}
	if code, out := as(t, e, token, "POST", "/api/v0/turns", `{"agent":"claude","session":"`+sess+`","prompt":"more"}`); code != 409 || !strings.Contains(out, queue.SessionRemoved) {
		t.Errorf("a turn of a removed session: %d %s", code, out)
	}
}
