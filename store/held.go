package store

import (
	"encoding/json"
	"fmt"

	"github.com/staysup/agentbus/event"
)

// heldSQL reads the turn and approval id of each approval.requested and
// approval.decided of the turns named (a JSON list of [session, turn]
// pairs). It names all three columns of events_turn_kind, so SQLite seeks
// only the approval rows of each turn, never the turn's other events. Only
// the two small fields are read out of each event's data, never the whole
// body. (Through events_by_turn it read every event of each turn: 372 ms for
// a page of turns of 2,000 events. store/identity.go has the same shape.)
const heldSQL = `SELECT e.kind, e.turn, COALESCE(json_extract(e.data, '$.approval'), '')
	FROM json_each(?) p CROSS JOIN events e INDEXED BY events_turn_kind
	ON e.session = json_extract(p.value, '$[0]') AND e.turn = json_extract(p.value, '$[1]')
		AND e.kind IN ('approval.requested', 'approval.decided')`

// HeldTurns is which of turns have a call held for a person now, keyed by
// turn id: an approval.requested of the turn with no approval.decided of its
// approval. A turn's view shows waiting-for-approval from it (A2A's
// auth-required), read when the turn is read; nothing keeps a copy.
//
// It reads only the approvals of the turns asked about, so its work follows
// the page, never the record. A decision is recorded on its request's
// session and turn: the gateway emits both on the request's own exchange
// (gateway.emit sets Session and Turn from it), the approvals API copies them
// from the request event (heldReplyOf), and the tool gate writes both from the
// hold's grant. (0.7.1, a scaling fix: the read of every approval in the
// record grew with each one ever stored, 7 ms of a 10 ms session list at 750
// of them. It was not what made lists slow under heavy load.)
func (s *Store) HeldTurns(turns []TurnRef) (map[string]bool, error) {
	held := map[string]bool{}
	if len(turns) == 0 {
		return held, nil
	}
	pairs := make([][2]string, len(turns))
	for i, t := range turns {
		pairs[i] = [2]string{t.Session, t.Turn}
	}
	names, err := json.Marshal(pairs)
	if err != nil {
		return nil, fmt.Errorf("store: read approvals: %w", err)
	}
	rows, err := s.r.Query(heldSQL, string(names))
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
	for _, r := range asked {
		if !decided[r.approval] {
			held[r.turn] = true
		}
	}
	return held, nil
}
