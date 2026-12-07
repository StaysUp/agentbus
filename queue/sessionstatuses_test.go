package queue

import (
	"strings"
	"testing"
)

// A page of sessions reads its statuses in one query, which searches
// session_status's key once per session it names and never scans the table
// (a list of 1,000 sessions must not read every status ever set).
func TestSessionStatusesUsesItsKey(t *testing.T) {
	q, _ := open(t)
	rows, err := q.db.Query("EXPLAIN QUERY PLAN "+sessionStatusesSQL, DefaultTeam, `["s1","s2"]`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(plan, " | ")
	if !strings.Contains(all, "SEARCH session_status USING INDEX sqlite_autoindex_session_status_1 (team=? AND session=?)") ||
		strings.Contains(all, "SCAN session_status") {
		t.Errorf("plan %q, want a search of session_status's key per session", all)
	}
}

// SessionStatuses gives each named session's status now, with its change
// number, as SessionStatus does one at a time; a session with none, or of
// another team, is left out.
func TestSessionStatuses(t *testing.T) {
	q, _ := open(t)
	person := &By{Kind: "person"}
	a, _, err := q.SetStatus(DefaultTeam, "s_a", "", statusAnswered, person, AnyStatus)
	if err != nil {
		t.Fatal(err)
	}
	b, _, err := q.SetStatus(DefaultTeam, "s_b", "", statusWorking, person, AnyStatus)
	if err != nil {
		t.Fatal(err)
	}
	if b, _, err = q.SetStatus(DefaultTeam, "s_b", "", statusRejected, person, AnyStatus); err != nil {
		t.Fatal(err)
	}
	if _, _, err := q.SetStatus("other", "s_c", "", statusAnswered, person, AnyStatus); err != nil {
		t.Fatal(err)
	}
	got, err := q.SessionStatuses(DefaultTeam, []string{"s_a", "s_b", "s_c", "s_none"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %+v, want s_a and s_b only", got)
	}
	for id, want := range map[string]SessionStatus{"s_a": a, "s_b": b} {
		one, err := q.SessionStatus(DefaultTeam, id)
		if err != nil {
			t.Fatal(err)
		}
		if g := got[id]; g.Status != want.Status || g.N != want.N || g.N != one.N || g.Status != one.Status || g.Turn != one.Turn {
			t.Errorf("%s: %+v, want %+v (SessionStatus %+v)", id, g, want, one)
		}
	}
	if got[`s_b`].Status != statusRejected {
		t.Errorf("s_b %q, want its latest, rejected", got["s_b"].Status)
	}
	if none, err := q.SessionStatuses(DefaultTeam, nil); err != nil || len(none) != 0 {
		t.Fatalf("no sessions: %+v %v", none, err)
	}
}
