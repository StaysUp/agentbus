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

// The triggers that give each start and end its number read the highest one
// given, at every start and end. Each read searches its partial index from
// the top, never every job (CodeRabbit on 0.6.14 part B: with no IS NOT NULL
// term SQLite could not use jobs_start_seq or jobs_end_seq). The triggers and
// the status's read of its positions use these same reads.
func TestStatusNumbersUseTheirIndexes(t *testing.T) {
	q, _ := open(t)
	for _, c := range []struct{ sql, index string }{
		{maxStartSQL, "jobs_start_seq"},
		{maxEndSQL, "jobs_end_seq"},
	} {
		rows, err := q.db.Query("EXPLAIN QUERY PLAN " + c.sql)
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
		if want := "SEARCH jobs USING COVERING INDEX " + c.index + " "; !strings.Contains(all, want) || strings.Contains(all, "SCAN") {
			t.Errorf("%s: plan %q, want a search of %s", c.sql, all, c.index)
		}
	}
	for _, c := range []struct{ trigger, sql string }{
		{"jobs_start_n", maxStartSQL},
		{"jobs_end_n_on_update", maxEndSQL},
		{"jobs_end_n_on_insert", maxEndSQL},
	} {
		var body string
		if err := q.db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'trigger' AND name = ?`, c.trigger).Scan(&body); err != nil {
			t.Fatalf("trigger %s: %v", c.trigger, err)
		}
		if !strings.Contains(body, c.sql) {
			t.Errorf("trigger %s does not read its number with %s:\n%s", c.trigger, c.sql, body)
		}
	}
}
