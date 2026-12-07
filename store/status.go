package store

// A session's status, as the record keeps it: session.status_changed events,
// the latest of which is the session's status in its views. They are written
// by control's queue, which owns each session's status, after the queue
// transaction that changed it (queue/watchstatus.go, DrainStatuses). The
// record never works a status out itself, and a runner may not send one
// (jobs.RunnerKinds).

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/staysup/agentbus/event"
)

// SessionStatus is the session's latest session.status_changed: its status,
// the turn it is tied to, and its seq. All empty when it has none.
func (s *Store) SessionStatus(session string) (status event.SessionStatus, turn string, seq int64, err error) {
	var st string
	err = s.r.QueryRow(`SELECT COALESCE(json_extract(data, '$.session_status'), ''), turn, seq FROM events
		WHERE session = ? AND kind = 'session.status_changed' ORDER BY seq DESC LIMIT 1`, session).Scan(&st, &turn, &seq)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", 0, nil
	}
	if err != nil {
		return "", "", 0, fmt.Errorf("store: read status: %w", err)
	}
	return event.SessionStatus(st), turn, seq, nil
}

// ApprovalRead is an approval.requested (Decided false) or approval.decided
// as the queue reads it: its seq, its turn and the approval's id.
type ApprovalRead struct {
	Seq      int64
	Turn     string
	Approval string
	Decided  bool
}

// approvalEventsSQL reads approval.requested and approval.decided past a seq,
// in seq order: two ranges of events_kind, merged.
const approvalEventsSQL = `SELECT seq, kind, turn, COALESCE(json_extract(data, '$.approval'), '') FROM events
	WHERE kind IN ('approval.requested', 'approval.decided') AND seq > ? ORDER BY seq LIMIT ?`

// ApprovalsAfter reads the approval.requested and approval.decided events
// with seq after after, oldest first, at most limit. Control's queue reads its
// approvals so, from a position it keeps (queue/watchstatus.go).
func (s *Store) ApprovalsAfter(after int64, limit int) ([]ApprovalRead, error) {
	rows, err := s.r.Query(approvalEventsSQL, after, limit)
	if err != nil {
		return nil, fmt.Errorf("store: read approvals: %w", err)
	}
	defer rows.Close()
	var out []ApprovalRead
	for rows.Next() {
		var e ApprovalRead
		var kind string
		if err := rows.Scan(&e.Seq, &kind, &e.Turn, &e.Approval); err != nil {
			return nil, fmt.Errorf("store: read approvals: %w", err)
		}
		e.Decided = kind == string(event.ApprovalDecided)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read approvals: %w", err)
	}
	return out, nil
}
