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
// So does the removal of one. The runner names its machine: the session stays
// on it (copyHeldBy).
var scratchTake = `COALESCE(json_extract(j.spec, '$.scratch'), json_extract(j.spec, '$.remove.scratch'), '') = ''
	OR (COALESCE(json_extract(r.caps, '$.scratch'), 0) != 0 AND ` + machineColOf("r") + ` != '')`

// scratchMachine is, in SQL, the machine of the scratch's removal in the row of
// jobs, "" for any other job. The job never stores one: the scratch's copies row
// says where it goes (takeSQL), and may change while the job waits, as when the
// first turn starts or is refused. With no row nothing is anywhere, so any runner
// takes it, and the machine is the one that did.
var scratchMachine = `CASE WHEN jobs.kind = '` + KindRemove + `' AND json_extract(jobs.spec, '$.remove.scratch') IS NOT NULL THEN COALESCE(
	(SELECT ` + copyMachine("sm") + ` FROM copies sm WHERE sm.id = ` + jobCopyKey("jobs") + ` AND sm.team = jobs.team),
	(SELECT ` + machineColOf("sr") + ` FROM attempts sa JOIN runners sr ON sr.id = sa.runner WHERE sa.id = jobs.attempt), '') ELSE '' END`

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

// decideScratch decides, as remove job j is handed to runnerID, whether the
// scratch it names goes: only when no session that works in it is open now
// (Lifecycle.InUse). The archive was decided earlier, and since then a session
// may have been brought back, or opened by a turn that still ran. The job says
// what was decided.
func (q *Queue) decideScratch(tx *sql.Tx, id string) error {
	var place string
	err := tx.QueryRow(`SELECT COALESCE(json_extract(spec, '$.remove.scratch'), '') FROM jobs WHERE id = ? AND kind = '`+KindRemove+`'`, id).Scan(&place)
	if errors.Is(err, sql.ErrNoRows) || err == nil && place == "" {
		return nil
	}
	if err != nil {
		return fmt.Errorf("queue: read scratch: %w", err)
	}
	used := true // with no record to ask, it stays
	if q.life != nil {
		if used, err = q.life.InUse(ids.WorkspaceID(place)); err != nil {
			return err
		}
	}
	shared := "false"
	if used {
		shared = "true"
	}
	if _, err := tx.Exec(`UPDATE jobs SET spec = json_set(spec, '$.remove.shared', json(?)) WHERE id = ?`, shared, id); err != nil {
		return fmt.Errorf("queue: write scratch: %w", err)
	}
	return nil
}

// ScratchMachines is the machine of each scratch of team whose first turn
// started, by the session whose scratch it is.
func (q *Queue) ScratchMachines(team string) (map[ids.SessionID]string, error) {
	rows, err := q.rd.Query(`SELECT s.id, `+copyMachine("s")+` FROM copies s WHERE s.team = ? AND s.kind = ?`, team, WorkspaceScratch)
	if err != nil {
		return nil, fmt.Errorf("queue: read scratch machines: %w", err)
	}
	defer rows.Close()
	out := map[ids.SessionID]string{}
	for rows.Next() {
		var id, m string
		if err := rows.Scan(&id, &m); err != nil {
			return nil, fmt.Errorf("queue: read scratch machines: %w", err)
		}
		out[ids.SessionID(id)] = m
	}
	return out, rows.Err()
}
