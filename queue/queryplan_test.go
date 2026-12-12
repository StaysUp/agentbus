package queue

import (
	"strings"
	"testing"
)

// Every Get reads its workspace's head (workspaceOf): each of its four
// parts searches jobs_workspace, never every job's JSON (2026-11-28: 4 ms a
// read at 1,000 jobs, and 870 reads at a start, 2.8 s of it).
func TestWorkspaceHeadUsesItsIndex(t *testing.T) {
	q, _ := open(t)
	rows, err := q.db.Query("EXPLAIN QUERY PLAN "+workspaceHeadSQL, DefaultTeam, "ws", DefaultTeam, "ws", DefaultTeam, "ws", DefaultTeam, "ws")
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
	if n := strings.Count(all, "USING INDEX jobs_workspace (team=? AND <expr>=? AND kind=?)"); n != 4 {
		t.Errorf("%d of the four parts search jobs_workspace:\n%s", n, all)
	}
}

// The triggers that give each end its number read the highest one given, at
// every end. The read searches its partial index from the top, never every
// job (CodeRabbit on 0.6.14 part B: with no IS NOT NULL term SQLite could not
// use jobs_end_seq).
func TestEndNumbersUseTheirIndex(t *testing.T) {
	q, _ := open(t)
	rows, err := q.db.Query("EXPLAIN QUERY PLAN " + maxEndSQL)
	if err != nil {
		t.Fatal(err)
	}
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(plan, " | ")
	if want := "SEARCH jobs USING COVERING INDEX jobs_end_seq "; !strings.Contains(all, want) || strings.Contains(all, "SCAN") {
		t.Errorf("plan %q, want a search of jobs_end_seq", all)
	}
	for _, trigger := range []string{"jobs_end_n_on_update", "jobs_end_n_on_insert"} {
		var body string
		if err := q.db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'trigger' AND name = ?`, trigger).Scan(&body); err != nil {
			t.Fatalf("trigger %s: %v", trigger, err)
		}
		if !strings.Contains(body, maxEndSQL) {
			t.Errorf("trigger %s does not read its number with %s:\n%s", trigger, maxEndSQL, body)
		}
	}
}

// The turn list's page reads the turns that ended before they started from
// its own time on, by jobs_ended_created, never every job the queue ever
// held, and needs no sort (2026-12-08: page 1 read all 3000 jobs of a test
// queue, each with its attempts, to keep the last hour's).
func TestNeverStartedUsesItsIndex(t *testing.T) {
	q, _ := open(t)
	rows, err := q.db.Query("EXPLAIN QUERY PLAN "+neverStartedSQL(neverStartedWhere+` AND created >= ?`), DefaultTeam, 5, MaxQueued)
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
	if !strings.Contains(all, "SEARCH jobs USING INDEX jobs_ended_created (team=? AND created>?)") || strings.Contains(all, "TEMP B-TREE") {
		t.Fatalf("plan %q: want a search of jobs_ended_created from the page's time, in order", all)
	}
}

// Every turn list reads the jobs whose turn has not started (Waiting). It
// searches jobs_queue for the three states a job can wait in, never every
// turn job the team ever had: read by kind through jobs_message it took
// 45 ms at 200,000 ended jobs, and 0.5 ms this way (Rhymer-Lcy's review of
// #333, 2026-12-10). The + on kind and the state list are both needed.
func TestWaitingUsesItsIndex(t *testing.T) {
	q, _ := open(t)
	rows, err := q.db.Query("EXPLAIN QUERY PLAN "+waitingSQL, DefaultTeam, MaxQueued)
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
	if !strings.Contains(all, "SEARCH jobs USING INDEX jobs_queue (team=? AND state=?)") {
		t.Fatalf("plan %q: want a search of jobs_queue by state", all)
	}
}
