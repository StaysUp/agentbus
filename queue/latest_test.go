package queue

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/staysup/agentbus/ids"
)

// A session's state is its latest turn's, read when the session is read: the
// turn asked for last, whatever ran or ended before it. Nothing is kept on
// the session; a session with no turn job has none.
func TestLatestTurns(t *testing.T) {
	q, _ := open(t)
	first := job(t, q, "")
	// The second is a shell line: a message to a session with a turn not
	// ended is offered to it as a note when its harness can take one, and is
	// then no turn (TestSteerFallbackIsNeverTheLatestTurn). A shell line is
	// always a turn.
	second, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "shell", Folder: "/x", Session: ids.SessionID(first.Session), Prompt: "again"}, Links{})
	if err != nil {
		t.Fatal(err)
	}
	other := job(t, q, "")
	if _, err := q.Cancel(DefaultTeam, other.ID); err != nil {
		t.Fatal(err)
	}
	got, err := q.LatestTurns(DefaultTeam, []string{string(first.Session), string(other.Session), "s_none"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[string(first.Session)].ID != second.ID || got[string(other.Session)].ID != other.ID {
		t.Fatalf("latest turns %+v: want %s and %s", got, second.ID, other.ID)
	}
	if s := TurnState(got[string(first.Session)].State); s != TurnSubmitted {
		t.Fatalf("a queued latest turn reads %s, want submitted", s)
	}
	if s := TurnState(got[string(other.Session)].State); s != TurnCanceled {
		t.Fatalf("a stopped latest turn reads %s, want canceled", s)
	}
}

// The read searches jobs_session_latest once per session and never scans
// jobs, however many jobs the queue holds.
func TestLatestTurnsUseTheirIndex(t *testing.T) {
	q, _ := open(t)
	names, _ := json.Marshal([]string{"s1", "s2"})
	rows, err := q.db.Query("EXPLAIN QUERY PLAN "+latestTurnsSQL, DefaultTeam, string(names))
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
	all := strings.Join(plan, " | ")
	// Not a covering index since 0.6.15: the search reads each row's steer
	// fields to step past a hidden job (latestTurnsSQL), newest first, so it
	// still stops at the first turn it finds.
	if !strings.Contains(all, "USING INDEX jobs_session_latest (team=? AND session=? AND kind=?)") ||
		!strings.Contains(all, "USING INTEGER PRIMARY KEY (rowid=?)") || len(scansOf(all, latestTurnsSQL, "jobs")) > 0 {
		t.Fatalf("plan %q: want one search of jobs_session_latest per session, and jobs read by rowid", all)
	}
}
