package queue

// The turns of a session with no working folder. Such a turn names no folder
// and no machine. It runs in its session's scratch, a folder the runner makes
// under its own work folder (runner/scratch.go), and any runner that can run
// its agent may take the first one.
//
// From then on the session belongs to that runner's machine. The fact is the
// copies row of the scratch's id, as a copy's place is: the row that already
// sends each later job of a workspace to the machine that holds its copy,
// refuses one whose machine was removed, and tells a removal where to go. It is
// written as the first turn starts, not as it ends, so a turn whose runner was
// lost half way leaves its session where its files are.

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/staysup/agentbus/ids"
)

// scratchTake: a turn in scratch goes only to a runner that says it makes one
// (Capabilities.Scratch). With none, it waits, as a turn in the box waits for a
// runner that builds one.
const scratchTake = `COALESCE(json_extract(j.spec, '$.scratch'), '') = '' OR j.kind != 'turn'
	OR COALESCE(json_extract(r.caps, '$.scratch'), 0) != 0`

// pinScratch records, as turn job j starts on runnerID, that its scratch is on
// that runner's machine. The first start says it; a later one changes nothing.
func pinScratch(tx *sql.Tx, j Job, runnerID string, now time.Time) error {
	if j.Kind != KindTurn || j.Spec.Scratch == "" {
		return nil
	}
	if _, err := tx.Exec(`INSERT INTO copies(id, team, runner, kind, folder, created) VALUES(?,?,?,?,'',?) ON CONFLICT DO NOTHING`,
		string(CopyKey(j.Spec.Workspace, j.Session)), j.Team, runnerID, WorkspaceScratch, nanos(now)); err != nil {
		return fmt.Errorf("queue: write scratch: %w", err)
	}
	return nil
}

// unpinScratch lets a scratch go to another machine again when turn job j, which
// was refused at its setup, is the only one that ever started there: nothing
// ran, so the scratch is empty, and the next turn may find a runner that can
// run it. Once another turn of its line has started, the machine stays.
func unpinScratch(tx *sql.Tx, j Job) error {
	if j.Kind != KindTurn || j.Spec.Scratch == "" {
		return nil
	}
	id := string(CopyKey(j.Spec.Workspace, j.Session))
	if _, err := tx.Exec(`DELETE FROM copies WHERE id = ? AND team = ? AND kind = ? AND NOT EXISTS (
			SELECT 1 FROM jobs o JOIN attempts a ON a.job = o.id
			WHERE o.team = ? AND `+jobCopyKey("o")+` = ? AND o.kind = 'turn' AND a.started IS NOT NULL
				AND NOT (a.state = 'failed' AND a.reason = ?))`,
		id, j.Team, WorkspaceScratch, j.Team, id, ReasonSetup); err != nil {
		return fmt.Errorf("queue: write scratch: %w", err)
	}
	return nil
}

// SessionMachine is the machine the session that owns the place ws runs on, once
// its first turn started, or "": a workspace's copy or a session's scratch, by
// the one row that routes its jobs.
//
// TODO(0.7.5 A1): the session's row reads its runner from here for a session
// with no folder; one with a folder has it on its session.folder.
func (q *Queue) SessionMachine(team string, ws ids.WorkspaceID) (string, error) {
	var m string
	err := q.rd.QueryRow(`SELECT `+copyMachine("s")+` FROM copies s WHERE s.id = ? AND s.team = ?`, string(ws), team).Scan(&m)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("queue: read the session's machine: %w", err)
	}
	return m, nil
}
