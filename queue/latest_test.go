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
	turnPlanOf(t, q, latestTurnsSQL)
}

// A session's first turn is the earliest one asked for, while the latest is
// the newest. A note waiting for a running turn is no turn: the first stays
// the running turn, and once the note is taken and becomes a turn of its own,
// the first is still that running turn.
func TestFirstTurns(t *testing.T) {
	q, _ := open(t)
	first := job(t, q, "")
	second, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "shell", Folder: "/x", Session: ids.SessionID(first.Session), Prompt: "again"}, Links{})
	if err != nil {
		t.Fatal(err)
	}
	other := job(t, q, "")
	if _, err := q.Cancel(DefaultTeam, other.ID); err != nil {
		t.Fatal(err)
	}
	got, err := q.FirstTurns(DefaultTeam, []string{string(first.Session), string(other.Session), "s_none"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[string(first.Session)].ID != first.ID || got[string(other.Session)].ID != other.ID {
		t.Fatalf("first turns %+v: want %s and %s", got, first.ID, other.ID)
	}
	if last, err := q.LatestTurns(DefaultTeam, []string{string(first.Session)}); err != nil || last[string(first.Session)].ID != second.ID {
		t.Fatalf("latest turn %+v (err %v), want %s", last, err, second.ID)
	}

	// A note offered to a running turn is hidden and no session's first or
	// latest turn; taken, it is a later turn.
	q2, _ := open(t)
	a, at, r := running(t, q2)
	note := message(t, q2, a.Session, steerSpec("", "and the docs"), Links{})
	firstOf := func() string {
		m, err := q2.FirstTurns(DefaultTeam, []string{a.Session})
		if err != nil {
			t.Fatal(err)
		}
		return m[a.Session].ID
	}
	if got := firstOf(); got != a.ID {
		t.Fatalf("first turn with a waiting note is %s, want %s", got, a.ID)
	}
	if _, err := q2.End(r.ID, at.ID, at.Number, firstEnd(a, Finish{Status: Finished})); err != nil {
		t.Fatal(err)
	}
	if nb, _ := take(t, q2, r); nb.ID != note.ID {
		t.Fatalf("took %s, want %s", nb.ID, note.ID)
	}
	if got := firstOf(); got != a.ID {
		t.Fatalf("first turn after the note ran is %s, want %s", got, a.ID)
	}
}

// The read searches jobs_session_latest once per session and never scans
// jobs, however many jobs the queue holds.
func TestFirstTurnsUseTheirIndex(t *testing.T) {
	q, _ := open(t)
	turnPlanOf(t, q, firstTurnsSQL)
}

func turnPlanOf(t *testing.T, q *Queue, query string) {
	t.Helper()
	names, _ := json.Marshal([]string{"s1", "s2"})
	rows, err := q.db.Query("EXPLAIN QUERY PLAN "+query, DefaultTeam, string(names))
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
	// fields to step past a hidden job, nearest end first, so it still stops
	// at the first turn it finds.
	if !strings.Contains(all, "USING INDEX jobs_session_latest (team=? AND session=? AND kind=?)") ||
		!strings.Contains(all, "USING INTEGER PRIMARY KEY (rowid=?)") || len(scansOf(all, query, "jobs")) > 0 {
		t.Fatalf("plan %q: want one search of jobs_session_latest per session, and jobs read by rowid", all)
	}
}
