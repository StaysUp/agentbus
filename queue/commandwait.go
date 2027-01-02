package queue

import "database/sql"

// CommandWait is what holds a handed-over command. Ahead includes every job
// in front of it, even when none of those jobs is a command.
type CommandWait struct {
	Ahead         int
	Command, Slot bool
}

// CommandWait reads the lane and the machine in one snapshot, in place of
// TurnsAhead. A runner that has taken the command already holds its place,
// even before the turn starts. Only a queued command can still be waiting.
func (q *Queue) CommandWait(team, id string) (CommandWait, error) {
	now := q.now()
	fresh := nanos(now.Add(-RunnerFresh))
	var w CommandWait
	var ready bool
	var places sql.NullInt64
	var caps sql.NullString
	var busy int
	err := q.readRow(commandWaitSQL, team, id, fresh, fresh, nanos(now)).Scan(
		&w.Ahead, &w.Command, &ready, &places, &caps, &busy)
	if err == sql.ErrNoRows {
		return CommandWait{}, nil
	}
	if err != nil || !ready {
		return CommandWait{Ahead: w.Ahead}, err
	}
	if c := capsOf(caps); c != nil && c.TakesJobs() && c.Storage.TakesTurns() {
		n := turnsAtOnce(places, c)
		w.Slot = n > 0 && busy >= n
	}
	return w, nil
}

// Only with a clear lane look for the runner of the command's machine.
// A free place on another machine cannot help it. Count the attempts Take
// would still hold after its sweep, including a finish saved for control.
var commandWaitSQL = boundNow(`WITH waiting AS (
	SELECT j.team, j.kind, j.session, j.spec, j.not_before, COUNT(o.id) AS ahead,
		COALESCE(MAX(o.kind = '` + KindExec + `' OR (o.kind = 'turn' AND json_extract(o.spec, '$.agent') IN ` + commandHarnesses + `)), 0) AS command
	FROM jobs j LEFT JOIN jobs o ON o.team = j.team AND o.id != j.id AND (` + laneTake() + `)
	WHERE j.team = ? AND j.id = ? AND j.state = 'queued' AND ` + delegatedJob("j") + `
	GROUP BY j.id)
	SELECT j.ahead, j.command, ` + due("j") + ` AND json_extract(j.spec, '$.awaits') IS NULL,
		r.at_once, r.caps, (SELECT COUNT(*) FROM attempts a JOIN jobs b ON b.id = a.job
			WHERE a.runner = r.id AND a.state IN ('taken','running') AND (a.lease_until > ` + nowParam + ` OR a.finish_hash IS NOT NULL)
			AND ` + delegatedJob("b") + `)
	FROM waiting j LEFT JOIN runners r ON j.ahead = 0 AND r.team = j.team AND r.removed IS NULL AND r.seen >= ?
		AND ` + machineColOf("r") + ` != '' AND ` + machineColOf("r") + ` = ` + jobMachine("j") + `
		AND r.protocol_at IS NULL AND COALESCE(json_extract(r.caps, '$.role'), '') = ''
		AND NOT EXISTS (SELECT 1 FROM copies s WHERE s.id = ` + jobCopyKey("j") + ` AND s.team = j.team AND s.closed IS NOT NULL)
		AND (` + labelsTake + `) AND (` + harnessTake + `) AND (` + needsTake + `) AND (` + removeTake + `) AND (` + scratchTake + `)`)
