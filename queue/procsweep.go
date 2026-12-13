package queue

import (
	"encoding/json"
	"fmt"
)

// MaxSweepTurns is the most turn ids one EndedOn asks about. A runner with
// more asks again.
const MaxSweepTurns = 500

// endedOnSQL picks, of the turn ids named (turn and exec jobs, by their turn
// column: a t_ turn id or a c_ command id), each one this runner ran and holds
// no live attempt of now: every attempt it made of the job has ended. One
// search of jobs_turn per id, and of attempts_job per job.
const endedOnSQL = `SELECT j.turn FROM json_each(?1) t JOIN jobs j ON j.turn = t.value
	WHERE EXISTS (SELECT 1 FROM attempts a WHERE a.job = j.id AND a.runner = ?2)
	AND NOT EXISTS (SELECT 1 FROM attempts a WHERE a.job = j.id AND a.runner = ?2 AND a.state IN (?3, ?4))`

// EndedOn is which of turns have ended on runner, by the record: the runner
// ran an attempt of the turn's job, and none of its attempts is taken or
// running now. A turn the runner never ran, or one no job names, is not in
// the answer, so a runner never stops what is not its own (a process another
// control's runner tagged). The runner stops what is still running of each
// (process sweep, 0.6.16).
func (q *Queue) EndedOn(runner string, turns []string) ([]string, error) {
	if len(turns) == 0 {
		return nil, nil
	}
	if len(turns) > MaxSweepTurns {
		turns = turns[:MaxSweepTurns]
	}
	names, err := json.Marshal(turns)
	if err != nil {
		return nil, fmt.Errorf("queue: read ended turns: %w", err)
	}
	rows, err := q.db.Query(endedOnSQL, string(names), runner, Taken, Running)
	if err != nil {
		return nil, fmt.Errorf("queue: read ended turns: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var turn string
		if err := rows.Scan(&turn); err != nil {
			return nil, fmt.Errorf("queue: read ended turns: %w", err)
		}
		out = append(out, turn)
	}
	return out, rows.Err()
}
