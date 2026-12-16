package queue

import (
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
)

// RanOn says the turn job of (session, turn) ran on runner and has ended
// there: the runner made an attempt of it and holds none taken or running.
// Control answers a runner's question of what it lacks of a turn only then
// (jobs/history.go), so a runner asks only of its own ended turns.
func (q *Queue) RanOn(runner, session, turn string) (bool, error) {
	return ranOn(q.db, runner, session, turn)
}

func ranOn(db rowReader, runner, session, turn string) (bool, error) {
	var n int
	err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM jobs j WHERE j.kind = 'turn' AND j.turn = ?1 AND j.session = ?2
		AND EXISTS (SELECT 1 FROM attempts a WHERE a.job = j.id AND a.runner = ?3)
		AND NOT EXISTS (SELECT 1 FROM attempts a WHERE a.job = j.id AND a.runner = ?3 AND a.state IN (?4, ?5)))`,
		turn, session, runner, Taken, Running).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("queue: read a turn: %w", err)
	}
	return n == 1, nil
}

// Ran reads RanOn from a queue's file, read only, with no other use of it:
// for the copy-and-swap rewrite of a runner's record (agentbus record
// compact), which asks control's queue what control's held check asks, with
// control up or not.
type Ran struct{ db *sql.DB }

// OpenRan opens the queue at path to read RanOn. It writes nothing and
// makes nothing: a file that is not a queue fails.
func OpenRan(path string) (*Ran, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Add("mode", "ro")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "query_only(1)")
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: q.Encode()}).String())
	if err != nil {
		return nil, fmt.Errorf("queue: open: %w", err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name IN ('jobs', 'attempts')`).Scan(&n); err != nil || n != 2 {
		_ = db.Close()
		return nil, fmt.Errorf("queue: %s is not a queue", path)
	}
	return &Ran{db: db}, nil
}

// RanOn is Queue.RanOn, read from the file.
func (r *Ran) RanOn(runner, session, turn string) (bool, error) {
	return ranOn(r.db, runner, session, turn)
}

// Close closes the file.
func (r *Ran) Close() error { return r.db.Close() }
