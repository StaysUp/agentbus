package store

import (
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
)

// A record a 0.6.14 development build made holds session.status_changed
// events. They are kept (no deleting data) and every read ignores them: they
// are no turn's event, no session activity, and no state of a session.
func TestRetiredStatusEventsAreIgnored(t *testing.T) {
	s := newStore(t)
	start := ev(event.TurnStarted, "s1")
	start.Turn = "t1"
	mustAppend(t, s, start)
	before, err := s.Snapshot()
	if err != nil || len(before.Sessions) != 1 {
		t.Fatalf("snapshot %+v, %v", before.Sessions, err)
	}
	old := ev(event.SessionStatusChanged, "s1")
	old.ID, old.Turn = "ss_q1", "t1"
	mustAppend(t, s, old)
	for _, f := range []Filter{{Turn: "t1"}, {Turn: "t1", TurnSession: "s1"}, {Turn: "t1", TurnSession: "s1", Run: true}} {
		recs, err := s.After(0, f, 100)
		if err != nil {
			t.Fatal(err)
		}
		if len(recs) != 1 || recs[0].Kind != event.TurnStarted {
			t.Fatalf("filter %+v: %d events, want the turn.started only", f, len(recs))
		}
	}
	after, err := s.Snapshot()
	if err != nil || len(after.Sessions) != 1 {
		t.Fatalf("snapshot %+v, %v", after.Sessions, err)
	}
	if after.Sessions[0].Last != before.Sessions[0].Last || after.Sessions[0].LastSeq != before.Sessions[0].LastSeq {
		t.Fatalf("the old status moved the session's activity: %+v, was %+v", after.Sessions[0], before.Sessions[0])
	}
	if recs, err := s.After(0, Filter{}, 100); err != nil || len(recs) != 2 {
		t.Fatalf("the record keeps %d events (%v), want both", len(recs), err)
	} else if strings.Contains(string(recs[0].Data), "status") {
		t.Fatalf("a turn.started carries a status: %s", recs[0].Data)
	}
}
