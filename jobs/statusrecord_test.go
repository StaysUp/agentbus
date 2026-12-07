package jobs

import (
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
)

// The queue's status changes reach the record through the adapter, each
// once, and the queue reads its approvals from the record.
func TestStatusRecordOf(t *testing.T) {
	q, st := openQS(t)
	rec := StatusRecordOf(st)
	c := queue.StatusChange{N: 7, Session: "s1", Turn: "t1", Status: "answered", By: &queue.By{Kind: "agent", Session: "s1", Turn: "t1", Agent: "a_1"}}
	for range 2 {
		if err := rec.RecordStatus(c); err != nil {
			t.Fatal(err)
		}
	}
	evs, err := st.EventsOfKind(string(event.SessionStatusChanged), 0, 10)
	if err != nil || len(evs) != 1 || evs[0].ID != StatusEventID(7) || evs[0].Status != event.StatusAnswered || evs[0].Turn != "t1" {
		t.Fatalf("recorded %+v, %v; want one answered of t1", evs, err)
	}
	// The change's number goes with it, so a client orders the event against
	// a session view's status_seq.
	if got := StatusEvent(c).StatusSeq; got != 7 {
		t.Fatalf("status_seq %d, want 7", got)
	}
	if held, err := rec.HoldsSession("s1"); err != nil || !held {
		t.Fatalf("HoldsSession(s1) = %v, %v", held, err)
	}
	if held, err := rec.HoldsSession("s_none"); err != nil || held {
		t.Fatalf("HoldsSession(s_none) = %v, %v", held, err)
	}
	// An approval the record stores is read by the queue after the commit,
	// as control wires it (api.New).
	q.UseStatusRecord(rec)
	st.OnStored(ApprovalsTo(q))
	j, _, err := q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Folder: "/x", Prompt: "hi"}, queue.Links{})
	if err != nil {
		t.Fatal(err)
	}
	r := newRunner(t, q)
	if _, _, ok, _, err := q.Take(r.ID, testLease, queue.LaneInteractive); err != nil || !ok {
		t.Fatalf("take: %v %v", ok, err)
	}
	if _, _, err := st.Append(event.Event{ID: "ar", Kind: event.ApprovalRequested, Session: j.Session, Turn: j.Turn, Approval: "ap1"}); err != nil {
		t.Fatal(err)
	}
	if now, err := q.SessionStatus(queue.DefaultTeam, j.Session); err != nil || now.Status != "waiting-for-approval" {
		t.Fatalf("status %+v, %v; want waiting-for-approval", now, err)
	}
}
