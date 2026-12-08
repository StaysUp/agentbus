package store

import (
	"testing"

	"github.com/staysup/agentbus/event"
)

// statusChanged is a session.status_changed as control's queue records it
// (jobs.StatusEvent).
func statusChanged(id, session, turn string, status event.SessionStatus) event.Event {
	e := ev(event.SessionStatusChanged, session)
	e.ID, e.Turn, e.SessionStatus = id, turn, status
	return e
}

func turnStarted(session, turn string) event.Event {
	e := ev(event.TurnStarted, session)
	e.Turn = turn
	return e
}

// The record works out no status itself: a turn's start and end store none.
// The latest session.status_changed control's queue recorded is the
// session's status, and one recorded twice is stored once.
func TestStatusIsTheQueuesRecorded(t *testing.T) {
	s := newStore(t)
	mustAppend(t, s, turnStarted("s1", "t1"))
	end := ev(event.TurnEnded, "")
	end.Turn, end.State, end.JobSession = "t1", "failed", "s1"
	mustAppend(t, s, end)
	if st, _, seq, err := s.SessionStatus("s1"); err != nil || st != "" || seq != 0 {
		t.Fatalf("the record worked out a status: %q %d %v", st, seq, err)
	}
	for _, e := range []event.Event{statusChanged("ss_q1", "s1", "t1", event.StatusWorking),
		statusChanged("ss_q2", "s1", "t1", event.StatusFailed), statusChanged("ss_q2", "s1", "t1", event.StatusFailed)} {
		if _, err := s.AppendOnce(e); err != nil {
			t.Fatal(err)
		}
	}
	st, turn, _, err := s.SessionStatus("s1")
	if err != nil || st != event.StatusFailed || turn != "t1" {
		t.Fatalf("status %q of %q (%v), want failed of t1", st, turn, err)
	}
	evs, err := s.EventsOfKind(string(event.SessionStatusChanged), 0, 10)
	if err != nil || len(evs) != 2 {
		t.Fatalf("%d status events (%v), want 2", len(evs), err)
	}
	if last := evs[1]; last.Session != "s1" || last.Turn != "t1" || last.Status != event.StatusFailed || last.ID == "" {
		t.Fatalf("event %+v", last)
	}
}

// A turn's events (Filter.Turn) leave its status out: the status is
// control's record of the session, and a runner that shares control's store
// forwards a turn's events by this filter, where control refuses a status.
func TestStatusNotATurnsEvent(t *testing.T) {
	s := newStore(t)
	mustAppend(t, s, turnStarted("s1", "t1"))
	if _, err := s.AppendOnce(statusChanged("ss_q1", "s1", "t1", event.StatusWorking)); err != nil {
		t.Fatal(err)
	}
	for _, f := range []Filter{{Turn: "t1"}, {Turn: "t1", TurnSession: "s1"}, {Turn: "t1", TurnSession: "s1", Run: true}} {
		recs, err := s.After(0, f, 100)
		if err != nil {
			t.Fatal(err)
		}
		if len(recs) != 1 || recs[0].Kind != event.TurnStarted {
			t.Fatalf("filter %+v: %d events", f, len(recs))
		}
	}
}

// OnStored tells of each stored event after the commit, with the lock
// released: the hook may use the store. An event stored once is told once.
func TestOnStoredAfterCommit(t *testing.T) {
	s := newStore(t)
	var told []string
	var seqs []int64
	s.OnStored(func(e event.Event) {
		seqs = append(seqs, e.Seq)
		if e.Session == "echo" {
			return
		}
		if _, _, _, err := s.SessionStatus(e.Session); err != nil { // takes no lock, reads committed
			t.Error(err)
		}
		if _, err := s.AppendOnce(event.Event{ID: "echo_" + e.ID, Kind: event.SessionRenamed, Session: "echo"}); err != nil {
			t.Error(err) // would hang if the store's lock were held
		}
		told = append(told, e.ID)
	})
	a := approval("s1", "t1", "ap1")
	if _, err := s.AppendOnce(a); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendOnce(a); err != nil {
		t.Fatal(err)
	}
	b := approval("s1", "t1", "ap2")
	if _, err := s.AppendOnceAll([]event.Event{b, a}); err != nil {
		t.Fatal(err)
	}
	if len(told) != 2 || told[0] != a.ID || told[1] != b.ID {
		t.Fatalf("told %v, want %s then %s, once each", told, a.ID, b.ID)
	}
	// Each as stored: with its seq, from a batch too (CodeRabbit on 0.6.14
	// part B).
	for _, q := range seqs {
		if q == 0 {
			t.Fatalf("told an event with no seq: %v", seqs)
		}
	}
}

func approval(session, turn, id string) event.Event {
	e := ev(event.ApprovalRequested, session)
	e.ID, e.Turn, e.Approval = "ar_"+id, turn, id
	return e
}
