package store

import (
	"fmt"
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
	held, err := s.HeldTurns([]TurnRef{{"s1", "t1"}, {"s1", "t2"}, {"s1", "t_none"}})
	if err != nil {
		t.Fatal(err)
	}
	if !held["t1"] || held["t2"] || len(held) != 1 {
		t.Fatalf("held %v, want only t1", held)
	}
	// Only the turns asked about are read.
	if held, err = s.HeldTurns([]TurnRef{{"s1", "t2"}}); err != nil || len(held) != 0 {
		t.Fatalf("held of t2 alone %v %v, want none", held, err)
	}
	if held, err = s.HeldTurns(nil); err != nil || len(held) != 0 {
		t.Fatalf("held of no turn %v %v, want none", held, err)
	}
	// A turn is named by its session: t1 of another session holds nothing.
	if held, err = s.HeldTurns([]TurnRef{{"s2", "t1"}}); err != nil || len(held) != 0 {
		t.Fatalf("held of s2/t1 %v %v, want none", held, err)
	}
}

// With thousands of decided approvals of other turns stored, the turns asked
// about read as they are (TestHeldTurnsSeekOnlyApprovalRows pins that only
// their rows are read).
func TestHeldTurnsReadsOnlyTheTurnsAsked(t *testing.T) {
	s := newStore(t)
	for i := range 2000 {
		turn := fmt.Sprintf("t_old%d", i)
		mustAppend(t, s, approval("s_big", turn, "ap_"+turn))
		d := ev(event.ApprovalDecided, "s_big")
		d.ID, d.Turn, d.Approval = "ad_"+turn, turn, "ap_"+turn
		mustAppend(t, s, d)
	}
	mustAppend(t, s, approval("s_big", "t_now", "ap_now"))
	held, err := s.HeldTurns([]TurnRef{{"s_big", "t_now"}})
	if err != nil || !held["t_now"] || len(held) != 1 {
		t.Fatalf("held %v %v, want t_now", held, err)
	}
	if held, err = s.HeldTurns([]TurnRef{{"s_big", "t_old7"}, {"s_big", "t_now"}}); err != nil || len(held) != 1 || !held["t_now"] {
		t.Fatalf("held %v %v, want t_now alone", held, err)
	}
}

// The read seeks each asked turn's approval rows alone, by all three columns
// of events_turn_kind, never every event of the turn: a turn that made 2,000
// calls has 4,000 other events, and through events_by_turn (turn, seq) the
// read went past each of them to check its kind (372 ms for a page of such
// turns, against 4 ms). store/identity.go records the same shape.
func TestHeldTurnsSeekOnlyApprovalRows(t *testing.T) {
	s := newStore(t)
	mustAppend(t, s, approval("s_big", "t_now", "ap_now"))
	for range 2000 {
		mustAppend(t, s, inTurn(event.ModelRequested, "s_big", "t_now"))
		mustAppend(t, s, inTurn(event.ModelResponded, "s_big", "t_now"))
	}
	if held, err := s.HeldTurns([]TurnRef{{"s_big", "t_now"}}); err != nil || !held["t_now"] {
		t.Fatalf("held %v %v, want t_now", held, err)
	}
	all := strings.Join(planOf(t, s, heldSQL, `[["s_big","t_now"]]`), " | ")
	if !strings.Contains(all, "INDEX events_turn_kind (session=? AND turn=? AND kind=?)") {
		t.Fatalf("plan %q: want each turn's approval rows sought by session, turn and kind", all)
	}
	if strings.Contains(all, "SCAN events") || strings.Contains(all, "SCAN e ") || strings.Contains(all, "events_by_turn") ||
		strings.Contains(all, "events_kind") {
		t.Fatalf("plan %q: want no scan, and no read of every event of a turn or every approval", all)
	}
}
