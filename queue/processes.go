package queue

// A turn's processes: GET /api/v0/turns/{id}/processes asks the runner of
// the machine that ran the turn which processes still carry the turn's tag
// (proctag), as a processes job (KindProcesses). It follows the home job:
// the API waits for it up to FolderWait, reads it once, and drops it. What
// the runner answers names command lines, so it is held in control's
// memory only (splitShown), never in the job's stored result.

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/staysup/agentbus/ids"
)

// ProcessList is what a processes job answers: each process that carried
// the turn's tag when the runner read its machine, oldest first. More: there
// were more than MaxProcesses, or their command lines passed
// MaxProcessBytes, and the rest are left out.
type ProcessList struct {
	Processes []TurnProcess `json:"processes"`
	More      bool          `json:"more,omitempty"`
}

// TurnProcess is one process of a turn, as its machine's runner read it.
type TurnProcess struct {
	PID int `json:"pid" doc:"Its process id on its machine."`
	// Command is its command line, its arguments joined by spaces, cut at
	// MaxCommandBytes.
	Command    string    `json:"command" doc:"Its command line: its arguments joined by spaces, as the process holds them. Cut at 2048 bytes (command_cut). A credential the runner handled is hidden in it."`
	CommandCut bool      `json:"command_cut,omitempty" doc:"command was longer than 2048 bytes and is cut there."`
	Started    time.Time `json:"started" doc:"When it started, by its machine's clock."`
	Seconds    int64     `json:"seconds" doc:"How long it had run, in whole seconds, when its machine's runner read it."`
}

// The bounds of one answer, so a finish fits the runner protocol's body
// (2 MiB) whatever the command lines hold: MaxProcessBytes counts them as
// JSON strings, escapes and quotes included.
const (
	MaxProcesses    = 1000
	MaxCommandBytes = 2048
	MaxProcessBytes = 1 << 20
)

// TurnMachine is the machine whose runner ran turn's job: the machine of
// the runner of its latest attempt. ok is false when no runner has taken
// the turn yet, or that runner reports no machine.
func (q *Queue) TurnMachine(team, turn string) (machine string, ok bool, err error) {
	var m sql.NullString
	err = q.readRow(`SELECT json_extract(r.caps, '$.machine')
		FROM jobs j JOIN attempts a ON a.job = j.id JOIN runners r ON r.id = a.runner
		WHERE j.team = ? AND j.turn = ? AND j.kind != ? ORDER BY a.number DESC LIMIT 1`, team, turn, KindExec).Scan(&m)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("queue: read turn machine: %w", err)
	}
	return m.String, m.String != "", nil
}

// OpenCopyMachine is the machine holding ws's open copy, when one exists.
func (q *Queue) OpenCopyMachine(team string, ws ids.WorkspaceID) (machine string, ok bool, err error) {
	if ws == "" {
		return "", false, nil
	}
	err = q.readRow(`SELECT `+copyMachine("s")+` FROM copies s WHERE s.team = ? AND s.id = ? AND s.closed IS NULL`,
		team, string(ws)).Scan(&machine)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("queue: read copy machine: %w", err)
	}
	return machine, machine != "", nil
}

// TurnAttempt is the attempt that runs turn now, or its command, and the name of
// the runner that holds it. ok is false when none does: no runner has taken it,
// it ended, or its lease ran out and a sweep said so.
func (q *Queue) TurnAttempt(team, turn string) (attempt, runner string, ok bool, err error) {
	err = q.readRow(`SELECT a.id, r.name FROM jobs j JOIN attempts a ON a.id = j.attempt JOIN runners r ON r.id = a.runner
		WHERE j.team = ? AND j.turn = ? AND a.state IN ('taken','running') ORDER BY a.taken DESC LIMIT 1`, team, turn).Scan(&attempt, &runner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, fmt.Errorf("queue: read turn attempt: %w", err)
	}
	return attempt, runner, true, nil
}

// AskProcesses makes a processes job (KindProcesses): the runner of machine
// lists the processes that carry turn's tag. The API waits for it up to
// FolderWait, reads it (ProcessesShown), and drops it (DropProcesses).
func (q *Queue) AskProcesses(team, machine, turn string) (Job, error) {
	return q.AskProcessesBy(team, machine, turn, nil)
}

// AskProcessesBy is AskProcesses asked by by: checked in the same transaction
// as the processes job cleanup and insert, so a revoked caller gets
// ErrTreeRevoked and changes nothing.
func (q *Queue) AskProcessesBy(team, machine, turn string, by *By) (Job, error) {
	// What an earlier ask left: a job its caller gave up on (cancelled) that
	// ended since. A job another caller is about to read was never
	// cancelled, and stays until that caller drops it.
	links := Links{ApplyBy: by}
	job, _, err := q.createAt(team, KindProcesses, "", Spec{Machine: machine, ProcessesOf: turn}, links, "", nil, nil, func(tx *sql.Tx) error {
		if _, err := askLive(tx, team, links); err != nil {
			return err
		}
		return dropJobsTx(tx, team, KindProcesses, `cancel = ?`, 1)
	}, nil)
	return job, err
}

// ProcessesShown is what processes job id answered. ok is false once
// control no longer holds it (FolderKeep passed, or control restarted), or
// the job answered no list.
func (q *Queue) ProcessesShown(id string) (*ProcessList, bool) {
	q.shownMu.Lock()
	defer q.shownMu.Unlock()
	s, ok := q.shown[id]
	return s.processes, ok && s.processes != nil
}

// DropProcesses removes the processes job id once ended, with its attempts,
// and what control holds of its answer: it is read once, and kept nowhere.
func (q *Queue) DropProcesses(team, id string) error {
	q.shownMu.Lock()
	delete(q.shown, id)
	q.shownMu.Unlock()
	return q.dropJobs(team, KindProcesses, `id = ?`, id)
}
