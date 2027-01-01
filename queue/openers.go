package queue

import (
	"encoding/json"
	"fmt"
)

// Who opened a session that 0.7.8 or before recorded, or a trial build of 0.8, by what its
// origin names: a turn, whose agent's key it was, or a timer, whose own. Each is one read,
// however many it names.
const (
	turnKeysSQL = `SELECT j.turn, COALESCE(json_extract(j.spec, '$.agent_key'), '') FROM json_each(?2) t CROSS JOIN jobs j INDEXED BY jobs_turn ON j.turn = t.value WHERE j.team = ?1`
	onKeysSQL   = `SELECT o.id, COALESCE(json_extract(o.timer, '$.key'), '') FROM json_each(?2) t CROSS JOIN ons o ON o.id = t.value WHERE o.team = ?1`
)

// KeysOfTurns are the keys turns acted with, their agents', by turn. One that no job
// holds is left out.
func (q *Queue) KeysOfTurns(team string, turns []string) (map[string]string, error) {
	return q.keysNamed(turnKeysSQL, team, turns)
}

// KeysOfTimers are the keys timers ask with, by on, of those that ended too.
func (q *Queue) KeysOfTimers(team string, ons []string) (map[string]string, error) {
	return q.keysNamed(onKeysSQL, team, ons)
}

func (q *Queue) keysNamed(query, team string, names []string) (map[string]string, error) {
	out := map[string]string{}
	if len(names) == 0 {
		return out, nil
	}
	list, err := json.Marshal(names)
	if err != nil {
		return nil, fmt.Errorf("queue: read who opened sessions: %w", err)
	}
	rows, err := q.rd.Query(query, team, string(list))
	if err != nil {
		return nil, fmt.Errorf("queue: read who opened sessions: %w", err)
	}
	for rows.Next() {
		var name, key string
		if err := rows.Scan(&name, &key); err != nil {
			rows.Close()
			return nil, fmt.Errorf("queue: read who opened sessions: %w", err)
		}
		if key != "" {
			out[name] = key
		}
	}
	if err := closeRows(rows); err != nil {
		return nil, fmt.Errorf("queue: read who opened sessions: %w", err)
	}
	return out, nil
}
