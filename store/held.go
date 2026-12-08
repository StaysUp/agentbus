package store

import (
	"fmt"

	"github.com/staysup/agentbus/event"
)

// heldSQL reads the turn and approval id of every approval.requested and
// approval.decided, in seq order, by the events_kind index. Only the two
// small fields are read out of each event's data, never the whole body.
const heldSQL = `SELECT kind, turn, COALESCE(json_extract(data, '$.approval'), '') FROM events
	WHERE kind IN ('approval.requested', 'approval.decided') ORDER BY seq`

// HeldTurns is the turns with a call held for a person now: an
// approval.requested with no approval.decided of its approval. A turn's view
// shows waiting-for-approval from it (A2A's auth-required), read when the
// turn is read; nothing keeps a copy. Approvals are few, like plan.usage, so
// one read by kind serves a whole page.
func (s *Store) HeldTurns() (map[string]bool, error) {
	rows, err := s.r.Query(heldSQL)
	if err != nil {
		return nil, fmt.Errorf("store: read approvals: %w", err)
	}
	defer rows.Close()
	type req struct{ turn, approval string }
	var asked []req
	decided := map[string]bool{}
	for rows.Next() {
		var kind, turn, approval string
		if err := rows.Scan(&kind, &turn, &approval); err != nil {
			return nil, fmt.Errorf("store: read approvals: %w", err)
		}
		if approval == "" {
			continue
		}
		if kind == string(event.ApprovalDecided) {
			decided[approval] = true
		} else if turn != "" {
			asked = append(asked, req{turn, approval})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read approvals: %w", err)
	}
	held := map[string]bool{}
	for _, r := range asked {
		if !decided[r.approval] {
			held[r.turn] = true
		}
	}
	return held, nil
}
