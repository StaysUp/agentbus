package jobs

import (
	"strconv"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// StatusRecordOf is control's store as where the queue's session statuses
// are recorded (queue.StatusRecorder). The queue imports nothing of the
// record, so the folder side, which uses the queue's types, never reaches it
// (layers_test.go).
func StatusRecordOf(st *store.Store) queue.StatusRecorder { return statusRecord{st} }

// statusRecord writes the queue's status changes to the record.
type statusRecord struct{ st *store.Store }

// StatusEventID is the record id of the queue's status change n: one
// session.status_changed per change, however often it is drained.
func StatusEventID(n int64) string { return "ss_q" + strconv.FormatInt(n, 10) }

// StatusEvent is change c as the record keeps it.
func StatusEvent(c queue.StatusChange) event.Event {
	e := event.Event{ID: StatusEventID(c.N), Kind: event.SessionStatusChanged, Time: c.Time, Session: c.Session,
		Turn: c.Turn, SessionStatus: event.SessionStatus(c.Status), Unanswered: c.Unanswered, StatusSeq: c.N}
	if c.Job != nil {
		// The turn's identity from control's job, as jobs/record.go binds a
		// runner's events: the change may reach the record before them.
		e.AgentID, e.Origin, e.Message = c.Job.Spec.AgentID, jobOrigin(*c.Job), c.Job.Links.Message
	}
	if c.By != nil {
		e.By = &event.By{Kind: c.By.Kind, Session: c.By.Session, Turn: c.By.Turn, Agent: c.By.Agent}
	}
	return e
}

func (r statusRecord) RecordStatus(c queue.StatusChange) error {
	_, err := r.st.AppendOnce(StatusEvent(c))
	return err
}

func (r statusRecord) HoldsSession(session string) (bool, error) { return r.st.Known(session) }

func (r statusRecord) Approvals(after int64, limit int) ([]queue.ApprovalEvent, error) {
	evs, err := r.st.ApprovalsAfter(after, limit)
	if err != nil {
		return nil, err
	}
	out := make([]queue.ApprovalEvent, len(evs))
	for i, e := range evs {
		out[i] = queue.ApprovalEvent{Seq: e.Seq, Turn: e.Turn, Approval: e.Approval, Decided: e.Decided}
	}
	return out, nil
}

// ApprovalsTo is control's record's signal to q that it stored an approval
// (store.OnStored): q reads the record's approvals past its own position at
// once (queue.ReadApprovals), so a held call shows without waiting for the
// tick. The signal carries nothing the queue relies on: a signal lost to a
// stop, or a read that fails here, is read by the tick, which reports it.
func ApprovalsTo(q *queue.Queue) func(event.Event) {
	return func(e event.Event) {
		switch e.Kind {
		case event.ApprovalRequested, event.ApprovalDecided:
			_ = q.ReadApprovals()
		}
	}
}
