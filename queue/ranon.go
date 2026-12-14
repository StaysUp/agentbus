package queue

import "fmt"

// RanOn says the turn job of (session, turn) ran on runner and has ended
// there: the runner made an attempt of it and holds none taken or running.
// Control answers a runner's question of what it lacks of a turn only then
// (jobs/history.go), so a runner asks only of its own ended turns.
func (q *Queue) RanOn(runner, session, turn string) (bool, error) {
	var n int
	err := q.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM jobs j WHERE j.kind = 'turn' AND j.turn = ?1 AND j.session = ?2
		AND EXISTS (SELECT 1 FROM attempts a WHERE a.job = j.id AND a.runner = ?3)
		AND NOT EXISTS (SELECT 1 FROM attempts a WHERE a.job = j.id AND a.runner = ?3 AND a.state IN (?4, ?5)))`,
		turn, session, runner, Taken, Running).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("queue: read a turn: %w", err)
	}
	return n == 1, nil
}
