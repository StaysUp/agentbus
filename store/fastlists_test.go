package store

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
)

// planTree is SQLite's plan for q, each step with its id and its parent's.
type planStep struct {
	id, parent int
	detail     string
}

func planTree(t *testing.T, s *Store, q string, args ...any) []planStep {
	t.Helper()
	rows, err := s.r.Query("EXPLAIN QUERY PLAN "+q, args...)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	defer rows.Close()
	var out []planStep
	for rows.Next() {
		var p planStep
		var unused int
		if err := rows.Scan(&p.id, &p.parent, &unused, &p.detail); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// under says step lies below a step whose detail starts with top.
func under(plan []planStep, step planStep, top string) bool {
	parent := map[int]planStep{}
	for _, p := range plan {
		parent[p.id] = p
	}
	for p, ok := parent[step.parent]; ok; p, ok = parent[p.parent] {
		if strings.HasPrefix(p.detail, top) {
			return true
		}
	}
	return false
}

// A fold from the start takes the replies' usage from events_replies alone,
// never a reply's row (0.7.0: through events_kind it read 50,000 rows, 9.6
// s of a 16.8 s first fold). A fold of a range keeps reading its few new
// replies by their seq.
func TestFoldFromStartReadsNoReplyRow(t *testing.T) {
	s := newStore(t)
	all := strings.Join(planOf(t, s, usageOf(0), 0, 9), " | ")
	if !strings.Contains(all, "COVERING INDEX events_replies") {
		t.Fatalf("plan %q: want the usage read from events_replies alone", all)
	}
	if strings.Contains(all, "TEMP B-TREE") {
		t.Fatalf("plan %q: want the replies grouped in the index's session order, with no sort", all)
	}
	if r := strings.Join(planOf(t, s, usageOf(5), 5, 9), " | "); !strings.Contains(r, "INDEX events_kind (kind=? AND seq>? AND seq<?)") {
		t.Fatalf("plan %q: want a range's replies found by their seq", r)
	}
}

// A page's totals read each listed turn's replies from events_replies by its
// session and turn, never every reply: with no statistics SQLite took the
// replies first for a page of 100 turns (0.7.0: 390 ms, every reply's index
// entry read for each page).
func TestTurnTotalsReadOnlyThePagesReplies(t *testing.T) {
	s := newStore(t)
	for _, n := range []int{1, 2, 100, 1000} {
		args := make([]any, 0, 2*n+2)
		for i := range n {
			args = append(args, "s", fmt.Sprintf("t%d", i))
		}
		args = append(args, 9, 9)
		all := strings.Join(planOf(t, s, turnTotalsSQL(n), args...), " | ")
		if !strings.Contains(all, "COVERING INDEX events_replies (kind=? AND session=? AND turn=?)") {
			t.Errorf("%d turns: plan %q: want each turn's replies searched by session and turn in events_replies", n, all)
		}
	}
}

// The turn list finds a turn's last call's reply by its exchange in
// events_replies, never by reading the turn's replies' rows one by one.
func TestTurnListFindsTheReplyByItsExchange(t *testing.T) {
	s := newStore(t)
	session := `e.kind = 'turn.started' AND e.turn <> '' AND e.seq <= ? AND e.session = ?`
	all := strings.Join(planOf(t, s, turnsSQL(session), 9, 9, 9, 9, "s", 101, 9), " | ")
	if !strings.Contains(all, "SEARCH p USING COVERING INDEX events_replies (kind=? AND session=? AND turn=? AND <expr>=?)") {
		t.Fatalf("plan %q: want the reply searched by its exchange in events_replies", all)
	}
}

// A turn's number counts its session's earlier turns once a session for the
// page, not once for each turn listed: for each turn of a session of 3,000
// turns that read 3,000 index entries (0.7.0: 30 ms of a 50 ms page).
func TestTurnNumbersCountOncePerSession(t *testing.T) {
	s := newStore(t)
	session := `e.kind = 'turn.started' AND e.turn <> '' AND e.seq <= ? AND e.session = ?`
	plan := planTree(t, s, turnsSQL(session), 9, 9, 9, 9, "s", 101, 9)
	found := false
	for _, p := range plan {
		if !strings.Contains(p.detail, "events_turn_started") {
			continue
		}
		found = true
		if !under(plan, p, "MATERIALIZE nb") {
			t.Errorf("the count of earlier turns (%q) is not made once a session, in nb", p.detail)
		}
	}
	if !found {
		t.Fatal("no count of earlier turns in the plan")
	}
}

// Numbers stay each turn's place in its session, counted from 1, on every
// page and with every filter: sessions interleaved, a page cut by limit, a
// page of one session, and one turn id in two sessions.
func TestTurnNumbersOnEveryPage(t *testing.T) {
	s := newStore(t)
	want := map[string]int{} // session/turn -> number
	count := map[string]int{}
	for i := range 23 {
		sess := []string{"sa", "sb", "sc"}[i%3]
		if i%5 == 0 {
			sess = "sa"
		}
		turn := fmt.Sprintf("t%02d", i)
		mustAppend(t, s, started(sess, turn, "hi"))
		count[sess]++
		want[sess+"/"+turn] = count[sess]
	}
	// The same turn id in two sessions.
	mustAppend(t, s, started("sb", "t_same", "hi"))
	count["sb"]++
	want["sb/t_same"] = count["sb"]
	mustAppend(t, s, started("sc", "t_same", "hi"))
	count["sc"]++
	want["sc/t_same"] = count["sc"]

	check := func(name string, l TurnList) {
		t.Helper()
		for _, tr := range l.Turns {
			if w := want[tr.Session+"/"+tr.ID]; tr.Number != w {
				t.Errorf("%s: %s/%s number %d, want %d", name, tr.Session, tr.ID, tr.Number, w)
			}
		}
	}
	for _, q := range []TurnQuery{{Limit: 4}, {Session: "sa", Limit: 3}, {Session: "sb", Limit: 100}} {
		seen := 0
		for {
			l, err := s.Turns(q)
			if err != nil {
				t.Fatal(err)
			}
			check(fmt.Sprintf("%+v", q), l)
			seen += len(l.Turns)
			if l.NextBefore == nil {
				break
			}
			q.Before = *l.NextBefore
		}
		if q.Session == "" && seen != len(want) {
			t.Fatalf("pages held %d turns, want %d", seen, len(want))
		}
	}
	for _, id := range []string{"t_same", "t07", "t00"} {
		l, err := s.Turns(TurnQuery{Turn: id, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		if len(l.Turns) == 0 {
			t.Fatalf("turn %s: not listed", id)
		}
		check("turn "+id, l)
	}
}

// A page's totals are what they were when the replies were read row by row:
// usage, cost and its completeness, for turns of two sessions on one page,
// the same turn id in both.
func TestTurnTotalsFromTheIndex(t *testing.T) {
	s := newStore(t)
	zero := 0
	mustAppend(t, s, started("s1", "t1", "a"))
	mustAppend(t, s, runOpened("s1", "t1", "h1"))
	mustAppend(t, s, turnCost("s1", "t1", 0.25, true))
	inc := turnCost("s1", "t1", 0.5, true)
	inc.Usage = &event.Usage{InputTokens: 7, OutputTokens: 1, CacheReadTokens: 3, CacheWriteTokens: 2, CacheWrite5mTokens: 2, OutputIncomplete: true}
	mustAppend(t, s, inc)
	mustAppend(t, s, runClosed("s1", "t1", "h1", &zero))
	mustAppend(t, s, started("s2", "t1", "b"))
	mustAppend(t, s, turnCost("s2", "t1", 1, false))
	noUsage := inTurn(event.ModelResponded, "s2", "t1")
	mustAppend(t, s, noUsage)
	l, err := s.Turns(TurnQuery{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Turn{}
	for _, tr := range l.Turns {
		got[tr.Session] = tr
	}
	a, b := got["s1"], got["s2"]
	if a.Usage == nil || a.Usage.InputTokens != 17 || a.Usage.OutputTokens != 3 || a.Usage.CacheReadTokens != 3 ||
		a.Usage.CacheWriteTokens != 2 || a.Usage.CacheWrite5mTokens != 2 || !a.Usage.OutputIncomplete {
		t.Errorf("s1 usage %+v", a.Usage)
	}
	if a.CostUSD == nil || *a.CostUSD != 0.75 || a.CostComplete {
		t.Errorf("s1 cost %v complete %v, want 0.75 and incomplete (an incomplete output)", a.CostUSD, a.CostComplete)
	}
	if a.State != TurnCompleted || a.Ended == nil {
		t.Errorf("s1 state %q ended %v, want completed", a.State, a.Ended)
	}
	if b.Usage == nil || b.Usage.InputTokens != 10 || b.CostComplete || b.State != TurnWorking {
		t.Errorf("s2: usage %+v complete %v state %q", b.Usage, b.CostComplete, b.State)
	}
}

// A start's migrations read the record only from where their last run
// ended, so a start reads the events since the last one, never every
// turn.started again (0.7.0: 2.1 s and 0.28 s of a 2.7 s start at 10,000
// turns). A session that came since, without a workspace or an agent, still
// gets them, as a hook session whose workspace could not be written did on
// the next start.
func TestMigrationsReadOnlyNewEvents(t *testing.T) {
	s := newStore(t)
	for _, c := range []struct {
		name, q string
		args    []any
		want    string
	}{
		{"sessions since", sessionsSinceSQL, []any{5, 9}, "INTEGER PRIMARY KEY (rowid>? AND rowid<?)"},
		{"turns since", latestTurnAgentsSQL, []any{5, 9}, "INDEX events_kind (kind=? AND seq>? AND seq<?)"},
		{"a session's own workspace", explicitWorkspaceSQL, []any{"s"}, "(session=? AND kind=?)"},
	} {
		plan := planOf(t, s, c.q, c.args...)
		all := strings.Join(plan, " | ")
		if !strings.Contains(all, c.want) {
			t.Errorf("%s: plan %q lacks %q", c.name, all, c.want)
		}
		for _, step := range plan {
			if tableScan.MatchString(step) {
				t.Errorf("%s: plan reads the table or an index end to end (%q)", c.name, step)
			}
		}
	}

	mustAppend(t, s, started("s1", "t1", "hi"))
	if n, err := s.MigrateWorkspaces(nil); err != nil || n != 1 {
		t.Fatalf("workspaces: %d, %v; want s1's", n, err)
	}
	if n, err := s.MigrateSessionAgents(time.Now()); err != nil || n != 1 {
		t.Fatalf("session agents: %d, %v; want s1's", n, err)
	}
	for _, key := range []string{workspacesSeq, sessionAgentsSeq} {
		if at, err := s.migratedTo(key); err != nil || at == 0 {
			t.Errorf("%s: read to %d, %v; want where the run read to kept", key, at, err)
		}
	}
	// A session that came since, as a hook's whose workspace write failed.
	mustAppend(t, s, started("s2", "t2", "hi"))
	if n, err := s.MigrateWorkspaces(nil); err != nil || n != 1 {
		t.Errorf("workspaces again: %d, %v; want s2's", n, err)
	}
	if n, err := s.MigrateSessionAgents(time.Now()); err != nil || n != 1 {
		t.Errorf("session agents again: %d, %v; want s2's", n, err)
	}
	// A queued session with no event yet is looked at by its seed.
	if n, err := s.MigrateWorkspaces([]WorkspaceSeed{{Session: "s3", Sandbox: true}}); err != nil || n != 1 {
		t.Errorf("a seed's session: %d, %v; want s3's", n, err)
	}
	if n, err := s.MigrateWorkspaces([]WorkspaceSeed{{Session: "s3", Sandbox: true}}); err != nil || n != 0 {
		t.Errorf("a third run: %d, %v; want nothing", n, err)
	}
}
