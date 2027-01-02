package queue

// Why a session takes no more turns, as far as the queue knows. One rule says so,
// where a turn is made (createAt) and where a session is shown (SessionsOver), so
// a client reads before it sends what a send would be refused with.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/staysup/agentbus/ids"
)

// placeState is what the queue holds of the workspace a session's turns run in.
type placeState struct {
	known   bool   // the queue has a row of it
	kind    string // that row's
	closed  bool
	removed bool   // its machine (workMachine) was removed
	machine string // the machine's name
	id      string // its id
	ended   bool   // no row, and the session ended with its first turn (sessionEnded)
}

// placeStateSQL reads placeState of each [session, workspace, machine] in ?2, in one
// read: machine is the one a turn of the session names.
var placeStateSQL = `SELECT p.session, c.id IS NOT NULL, COALESCE(c.kind, ''), c.closed IS NOT NULL,
	COALESCE(` + machineGone("?1", "p.machine") + `, 0), ` + machineName("?1", "p.machine") + `, COALESCE(p.machine, ''),
	CASE WHEN c.id IS NULL THEN ` + sessionEnded("p.session") + ` ELSE 0 END
	FROM (SELECT json_extract(value, '$[0]') AS session, json_extract(value, '$[1]') AS copy,
		` + workMachine("?1", "json_extract(value, '$[1]')", "json_extract(value, '$[2]')") + ` AS machine FROM json_each(?2)) p
	LEFT JOIN copies c ON c.id = p.copy AND c.team = ?1`

// placeStates is the placeState of each session in turns, which holds the spec of a
// turn of it: its workspace (CopyKey) and the machine it names.
func placeStates(db interface {
	Query(string, ...any) (*sql.Rows, error)
}, team string, turns map[ids.SessionID]Spec) (map[ids.SessionID]placeState, error) {
	list := make([][3]string, 0, len(turns))
	for session, spec := range turns {
		list = append(list, [3]string{string(session), string(CopyKey(spec.Workspace, string(session))), spec.Machine})
	}
	arg, err := json.Marshal(list)
	if err != nil {
		return nil, fmt.Errorf("queue: read session: %w", err)
	}
	rows, err := db.Query(placeStateSQL, team, string(arg))
	if err != nil {
		return nil, fmt.Errorf("queue: read session: %w", err)
	}
	defer rows.Close()
	out := make(map[ids.SessionID]placeState, len(turns))
	for rows.Next() {
		var session string
		var s placeState
		if err := rows.Scan(&session, &s.known, &s.kind, &s.closed, &s.removed, &s.machine, &s.id, &s.ended); err != nil {
			return nil, fmt.Errorf("queue: read session: %w", err)
		}
		out[ids.SessionID(session)] = s
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("queue: read session: %w", err)
	}
	return out, nil
}

// refusal is why a new job of kind is not made in this place, or nil.
func (s placeState) refusal(kind string) error {
	switch {
	case s.closed:
		return ErrSessionClosed
	case s.removed && !folderKind(kind):
		return &RunnerRemovedError{Machine: s.machine, ID: s.id}
	case s.ended && kind == KindTurn:
		return ErrSessionEnded
	}
	return nil
}

// SessionsOver is why each session in turns takes no more turns, for those that
// take none: what a turn of it would be refused with, in the order createAt asks.
// turns holds such a turn's spec: its place, and its agent when it has one.
func (q *Queue) SessionsOver(team string, turns map[ids.SessionID]Spec) (map[ids.SessionID]error, error) {
	if len(turns) == 0 {
		return nil, nil
	}
	states, err := placeStates(q.rd, team, turns)
	if err != nil {
		return nil, err
	}
	out := map[ids.SessionID]error{}
	for session, spec := range turns {
		s := states[session]
		var w *Workspace
		if s.known {
			w = &Workspace{Kind: s.kind}
		}
		if no := turnRefusalIn(KindTurn, spec, w); no != nil {
			out[session] = no
		} else if err := s.refusal(KindTurn); err != nil {
			out[session] = err
		}
	}
	return out, nil
}

// Refused is the sentence a caller is told for err, one of those a job is not made
// for since its session takes no more turns, or no machine can run it now
// (NeedsError, in the words that name nobody), and its status; "" for any other.
func Refused(err error) (why string, status int) {
	var removed *RunnerRemovedError
	var mode *ModeRefused
	var unmet *NeedsError
	switch {
	case errors.As(err, &removed):
		return removed.Error(), 409
	case errors.As(err, &unmet):
		return unmet.Error(), 409
	case errors.As(err, &mode):
		return mode.Why, 409
	case errors.Is(err, ErrSessionClosed):
		return SessionClosed, 409
	case errors.Is(err, ErrSessionEnded):
		return SessionEnded, 409
	}
	return "", 0
}

// SessionClosed is why a session closed before close was retired takes no turn.
const SessionClosed = "this session is closed; it takes no more turns"
