package store

import (
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
)

func approval(session, turn, id string) event.Event {
	e := ev(event.ApprovalRequested, session)
	e.ID, e.Turn, e.Approval = "ar_"+id, turn, id
	return e
}

// A turn is held while an approval.requested of it has no approval.decided;
// an answer read before its request leaves nothing held.
func TestHeldTurns(t *testing.T) {
	s := newStore(t)
	mustAppend(t, s, approval("s1", "t1", "ap1"))
	mustAppend(t, s, approval("s1", "t2", "ap2"))
	d := ev(event.ApprovalDecided, "s1")
	d.ID, d.Turn, d.Approval = "ad_ap2", "t2", "ap2"
	mustAppend(t, s, d)
	held, err := s.HeldTurns()
	if err != nil {
		t.Fatal(err)
	}
	if !held["t1"] || held["t2"] || len(held) != 1 {
		t.Fatalf("held %v, want only t1", held)
	}
}

// The read goes by the events_kind index and never scans the record.
func TestHeldTurnsUsesTheKindIndex(t *testing.T) {
	s := newStore(t)
	rows, err := s.r.Query("EXPLAIN QUERY PLAN " + heldSQL)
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
	if !strings.Contains(all, "USING INDEX events_kind") || strings.Contains(all, "SCAN events") {
		t.Fatalf("plan %q, want a search of events_kind", all)
	}
}
