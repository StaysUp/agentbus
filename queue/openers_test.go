package queue

import (
	"strings"
	"testing"
)

// Who opened old sessions is one search for each turn or timer named, never a scan.
func TestOpenersUseTheirIndexes(t *testing.T) {
	q := keysQueue(t)
	for query, want := range map[string]string{
		turnKeysSQL: "SEARCH j USING INDEX jobs_turn (turn=?)",
		onKeysSQL:   "SEARCH o USING INDEX sqlite_autoindex_ons_1 (id=?)",
	} {
		rows, err := q.db.Query("EXPLAIN QUERY PLAN "+query, DefaultTeam, `["x"]`)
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
		if all := strings.Join(plan, " | "); !strings.Contains(all, want) || strings.Contains(all, "SCAN j") || strings.Contains(all, "SCAN o") {
			t.Errorf("%s: plan %q, want %q", query, all, want)
		}
	}
}
