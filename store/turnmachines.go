package store

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/staysup/agentbus/event"
)

// turnsTakenSQL reads, for each turn of a JSON list of [session, turn]
// pairs, by its place in the list, its latest turn.taken: the runner it
// names and its time, as a JSON pair. A turn.taken carries no session of
// its own (job_session names it), so each turn is one search of
// events_turn_kind with an empty session.
const turnsTakenSQL = `SELECT w.key, COALESCE((SELECT json_array(COALESCE(json_extract(e.data, '$.runner'), ''), e.time) FROM events e INDEXED BY events_turn_kind
		WHERE e.session = '' AND e.turn = json_extract(w.value, '$[1]') AND e.kind = 'turn.taken'
		AND COALESCE(json_extract(e.data, '$.job_session'), '') IN ('', json_extract(w.value, '$[0]'))
		ORDER BY e.seq DESC LIMIT 1), '')
	FROM json_each(?) w`

// Taken is a turn's latest turn.taken: the runner it names and when control
// recorded it. The zero Taken: the record holds none.
type Taken struct {
	Machine string
	Time    time.Time
}

// TurnsTaken is each of turns' latest turn.taken, in the order of turns: the
// zero Taken for a turn the record holds none of. It is one read, however
// many turns it names.
func (s *Store) TurnsTaken(turns []TurnRef) ([]Taken, error) {
	out := make([]Taken, len(turns))
	pairs := make([][2]string, len(turns))
	for i, t := range turns {
		pairs[i] = [2]string{t.Session, t.Turn}
	}
	list, err := json.Marshal(pairs)
	if err != nil {
		return nil, fmt.Errorf("store: read turns taken: %w", err)
	}
	rows, err := s.r.Query(turnsTakenSQL, string(list))
	if err != nil {
		return nil, fmt.Errorf("store: read turns taken: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var i int
		var pair string
		if err := rows.Scan(&i, &pair); err != nil {
			return nil, fmt.Errorf("store: read turns taken: %w", err)
		}
		if pair == "" {
			continue
		}
		var v [2]json.RawMessage
		var machine string
		var at int64
		if json.Unmarshal([]byte(pair), &v) != nil || json.Unmarshal(v[0], &machine) != nil || json.Unmarshal(v[1], &at) != nil {
			return nil, fmt.Errorf("store: read turns taken: a row is not a runner and a time")
		}
		out[i] = Taken{Machine: machine, Time: time.Unix(0, at).UTC()}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read turns taken: %w", err)
	}
	return out, nil
}

// turnStepsSQL reads a turn's steps (event.TurnStep): its latest run.started's,
// the first of its model.requested that carries any, and, for a turn that
// did not start, its latest turn.ended's, which carries no session of its
// own (job_session names it).
const turnStepsSQL = `SELECT
	COALESCE((SELECT json_extract(data, '$.steps') FROM events INDEXED BY events_turn_kind
		WHERE session = ?1 AND turn = ?2 AND kind = 'run.started' ORDER BY seq DESC LIMIT 1), ''),
	COALESCE((SELECT json_extract(data, '$.steps') FROM events INDEXED BY events_turn_kind
		WHERE session = ?1 AND turn = ?2 AND kind = 'model.requested' AND json_extract(data, '$.steps') IS NOT NULL ORDER BY seq LIMIT 1), ''),
	COALESCE((SELECT json_extract(data, '$.steps') FROM events INDEXED BY events_turn_kind
		WHERE session = '' AND turn = ?2 AND kind = 'turn.ended' AND COALESCE(json_extract(data, '$.job_session'), '') IN ('', ?1)
		ORDER BY seq DESC LIMIT 1), '')`

// TurnSteps is the steps of turn's start and of its first call, as their
// events carry them: start from its latest run.started, or from its
// turn.ended when it has none (a turn that did not start); call from the
// first model.requested that carries any. Nil where the record holds none.
func (s *Store) TurnSteps(session, turn string) (start, call []event.TurnStep, err error) {
	var started, called, ended string
	if err := s.r.QueryRow(turnStepsSQL, session, turn).Scan(&started, &called, &ended); err != nil {
		return nil, nil, fmt.Errorf("store: read a turn's steps: %w", err)
	}
	if started == "" {
		started = ended
	}
	for _, f := range []struct {
		raw string
		to  *[]event.TurnStep
	}{{started, &start}, {called, &call}} {
		if f.raw != "" && json.Unmarshal([]byte(f.raw), f.to) != nil {
			return nil, nil, fmt.Errorf("store: read a turn's steps: they are not steps")
		}
	}
	return start, call, nil
}
