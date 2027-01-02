package queue

import (
	"encoding/json"
	"fmt"
	"strings"
)

// latestTurnsSQL picks each named session's latest turn job: the one asked
// for last (created, then rowid), one search of the jobs_session_latest
// index per session, read through its rowid, never a scan of jobs
// (TestLatestTurnsUseTheirIndex). A hidden job (a message offered as a note,
// notes.go) is no turn, so it is never a session's latest: the working turn
// it was offered to stays the latest while it waits, and after it is
// delivered.
var latestTurnsSQL = `SELECT ` + jobCols + ` FROM jobs WHERE rowid IN (
	SELECT (SELECT j.rowid FROM jobs j WHERE j.team = ?1 AND j.session = s.value AND j.kind = 'turn'
		AND NOT ` + hidden("j") + `
		ORDER BY j.created DESC, j.rowid DESC LIMIT 1)
	FROM json_each(?2) s)`

// firstTurnsSQL picks each named session's earliest turn job, the same way
// latestTurnsSQL picks the latest: one index search per session, hidden
// jobs skipped.
var firstTurnsSQL = `SELECT ` + jobCols + ` FROM jobs WHERE rowid IN (
	SELECT (SELECT j.rowid FROM jobs j WHERE j.team = ?1 AND j.session = s.value AND j.kind = 'turn'
		AND NOT ` + hidden("j") + `
		ORDER BY j.created, j.rowid LIMIT 1)
	FROM json_each(?2) s)`

// LatestTurns is the latest turn job of each of sessions that has one, keyed
// by session, in one read however many it names. A session shows its latest
// turn's state (TurnState); it keeps none of its own, so nothing here is
// stored: the jobs are read as they are now.
func (q *Queue) LatestTurns(team string, sessions []string) (map[string]Job, error) {
	return q.turnsBy(latestTurnsSQL, team, sessions)
}

// FirstTurns is the earliest turn job of each of sessions that has one, keyed
// by session, in one read however many it names.
func (q *Queue) FirstTurns(team string, sessions []string) (map[string]Job, error) {
	return q.turnsBy(firstTurnsSQL, team, sessions)
}

// TurnsStarted is the jobs of team, among ids, whose turn has started: an
// attempt reported turn.created. One read, however many ids it names. A job
// read without its attempts (FirstTurns, listJobs) cannot say this itself.
func (q *Queue) TurnsStarted(team string, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	for len(ids) > 0 {
		n := min(len(ids), 500)
		args := []any{team}
		for _, id := range ids[:n] {
			args = append(args, id)
		}
		ids = ids[n:]
		rows, err := q.rd.Query(`SELECT DISTINCT a.job FROM attempts a
			JOIN jobs j ON j.id = a.job AND j.team = ?
			JOIN attempt_events e ON e.attempt = a.id AND e.kind = 'turn.created'
			WHERE a.job IN (`+strings.Repeat(",?", n)[1:]+`)`, args...)
		if err != nil {
			return nil, fmt.Errorf("queue: read jobs: %w", err)
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, fmt.Errorf("queue: read jobs: %w", err)
			}
			out[id] = true
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, fmt.Errorf("queue: read jobs: %w", err)
		}
	}
	return out, nil
}

func (q *Queue) turnsBy(query, team string, sessions []string) (map[string]Job, error) {
	out := map[string]Job{}
	if len(sessions) == 0 {
		return out, nil
	}
	names, err := json.Marshal(sessions)
	if err != nil {
		return nil, fmt.Errorf("queue: read jobs: %w", err)
	}
	list, err := q.listJobs(query, team, string(names))
	if err != nil {
		return nil, err
	}
	for _, j := range list {
		out[j.Session] = j
	}
	return out, nil
}
