package queue

import (
	"strconv"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/store"
)

// testStatuses is control's real store as where the queue records its
// status changes, as jobs.StatusRecordOf wires it; the queue's tests cannot
// import jobs.
type testStatuses struct{ *store.Store }

func (r testStatuses) RecordStatus(c StatusChange) error {
	e := event.Event{ID: "ss_q" + strconv.FormatInt(c.N, 10), Kind: event.SessionStatusChanged, Time: c.Time, Session: c.Session,
		Turn: c.Turn, SessionStatus: event.SessionStatus(c.Status), Unanswered: c.Unanswered}
	if c.By != nil {
		e.By = &event.By{Kind: c.By.Kind, Session: c.By.Session, Turn: c.By.Turn, Agent: c.By.Agent}
	}
	_, err := r.Store.AppendOnce(e)
	return err
}

func (r testStatuses) HoldsSession(session string) (bool, error) { return r.Store.Known(session) }

func (r testStatuses) Approvals(after int64, limit int) ([]ApprovalEvent, error) {
	evs, err := r.Store.ApprovalsAfter(after, limit)
	out := make([]ApprovalEvent, len(evs))
	for i, e := range evs {
		out[i] = ApprovalEvent{Seq: e.Seq, Turn: e.Turn, Approval: e.Approval, Decided: e.Decided}
	}
	return out, err
}

// turnEnded is job j's turn.ended as control records it (jobs.recordTurnEnded).
func turnEnded(t *testing.T, q *Queue, j Job, id string) event.Event {
	t.Helper()
	e := event.Event{ID: id, Kind: event.TurnEnded, Turn: j.Turn, JobSession: j.Session, State: TurnState(j.State), EndSeq: j.EndSeq}
	if l := j.Links; l.ResultOf != nil {
		e.Origin = &event.Origin{Kind: event.OriginResult, Session: l.ResultOf.Session, Turn: l.ResultOf.Turn}
	} else if l.Retry != nil {
		e.Origin = &event.Origin{Kind: event.OriginRetry, Session: j.Session, Turn: l.Retry.Of}
	}
	return e
}

// recordOf is q's record, the store its status changes go to.
func recordOf(q *Queue) *store.Store { return q.status.rec.(testStatuses).Store }

// The queue's status words are the record's.
func TestStatusWordsAreTheRecords(t *testing.T) {
	for q, r := range map[string]event.SessionStatus{statusWorking: event.StatusWorking, statusWaitingForApproval: event.StatusWaitingForApproval,
		statusAnswered: event.StatusAnswered, statusInputRequired: event.StatusInputRequired, statusFailed: event.StatusFailed,
		statusRejected: event.StatusRejected, statusStopped: event.StatusStopped} {
		if q != string(r) || finalStatus(q) != r.Final() || SettableStatus(q) != r.Settable() {
			t.Fatalf("queue status word %q differs from the record's %q", q, r)
		}
	}
}
