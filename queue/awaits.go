package queue

// A turn of a workspace that is still being made. A workspace asked for on a
// typed folder is made only once its machine's runner has checked the
// folder (folder.go): until then POST /api/v0/workspaces has named it, but
// the record does not hold it. A session opened there, and its turns, are
// accepted all the same (api: pendingWorkspace). Each such turn's job names
// the folder check it waits for (Spec.Awaits) and has no folder yet, so no
// runner takes it (Take). One rule settles it (settleAwaitsTx), once the
// check has ended:
//
//   - the check made the workspace: each waiting turn gets the workspace's
//     folders, as the record holds them, and waits no more;
//   - it did not (refused, stopped, or lost): each waiting turn ends failed,
//     with the check's own reason.
//
// The rule runs where the check ends (End), where a waiting turn is made
// (createAt), so a turn made after the check ended is settled at once, and
// in every sweep (sweepTx), for a check that ended without End (a stop, a
// lost runner, a wait that ran out). End writes the made workspace's
// folders in the same write that ends the check, so no turn ever sees an
// ended check that made a workspace while it still waits.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/staysup/agentbus/event"
)

// AwaitsGone is why no workspace was made when its folder check ended without a
// reason of its own.
const AwaitsGone = "the workspace was not made: its folder check ended without registering the folder; make the workspace again"

// settleAwaitsTx settles the turns of team waiting for folder check check,
// if it has ended: their folders filled in, or ended failed with its reason.
func settleAwaitsTx(tx *sql.Tx, team, check string, now int64) error {
	var state string
	var ended sql.NullInt64
	var raw sql.NullString
	err := tx.QueryRow(`SELECT state, ended, result FROM jobs WHERE id = ? AND team = ? AND kind = ?`, check, team, KindFolder).
		Scan(&state, &ended, &raw)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// No such check: nothing will make the workspace.
		return failAwaitsTx(tx, team, check, "", now)
	case err != nil:
		return fmt.Errorf("queue: read folder check: %w", err)
	case !ended.Valid:
		return nil
	}
	res, _ := ReadResult(json.RawMessage(raw.String))
	if state == Finished && res.Workspace != "" && (res.FolderRef != "" || len(res.Places) > 0) {
		// One folder is named by its reference, several by their places,
		// as the API fills a turn of a made workspace (api/runs.go).
		var fill string
		var arg any
		if len(res.Places) > 0 {
			b, err := json.Marshal(res.Places)
			if err != nil {
				return fmt.Errorf("queue: folder check places: %w", err)
			}
			fill, arg = `json_set(json_remove(spec, '$.awaits'), '$.awaited', ?3, '$.folders', json(?1))`, string(b)
		} else {
			fill, arg = `json_set(json_remove(spec, '$.awaits'), '$.awaited', ?3, '$.folder_ref', ?1)`, res.FolderRef
		}
		if _, err := tx.Exec(`UPDATE jobs SET spec = `+fill+`, updated = ?2
			WHERE team = ?4 AND state = 'queued' AND json_extract(spec, '$.awaits') = ?3`, arg, now, check, team); err != nil {
			return fmt.Errorf("queue: write job: %w", err)
		}
		return nil
	}
	return failAwaitsTx(tx, team, check, res.Refused, now)
}

// FolderRefused is why a session takes no turns when the check of its folder made
// no workspace, and why each turn waiting for it ends. refused is the check's own
// reason, "" for none. One too long to show is read at the check, which is named.
func FolderRefused(check, refused string) string {
	if refused == "" {
		refused = "its check ended with no answer"
	}
	return event.Named(refused, "its check says why, and that is too long to show here: read it at GET /api/v0/machine-actions/"+check, func(refused string) string {
		return "this session's folder cannot be used, so the session takes no turns: " + refused + ". Start a new session"
	})
}

// failAwaitsTx ends every queued turn of team waiting for check, failed
// with FolderRefused: a turn that cannot start ends failed, with its reason, so
// the record says what was tried (turn.ended, by the reconciler).
func failAwaitsTx(tx *sql.Tx, team, check, refused string, now int64) error {
	res, _ := json.Marshal(Result{Refused: FolderRefused(check, refused), Status: 400}) // 400, as the check's own refusal answers
	if _, err := tx.Exec(`UPDATE jobs SET state = ?, reason = ?, result = ?, updated = ?, ended = ?
		WHERE team = ? AND state = 'queued' AND json_extract(spec, '$.awaits') = ?`,
		Failed, ReasonSetup, string(res), now, now, team, check); err != nil {
		return fmt.Errorf("queue: write job: %w", err)
	}
	return nil
}

// settleAllAwaitsTx settles every check a queued turn waits for that has
// ended (sweepTx).
func settleAllAwaitsTx(tx *sql.Tx, now int64) error {
	rows, err := tx.Query(`SELECT DISTINCT j.team, json_extract(j.spec, '$.awaits') FROM jobs j
		WHERE j.state = 'queued' AND json_extract(j.spec, '$.awaits') IS NOT NULL
		AND NOT EXISTS (SELECT 1 FROM jobs c WHERE c.id = json_extract(j.spec, '$.awaits') AND c.team = j.team AND c.ended IS NULL)`)
	if err != nil {
		return fmt.Errorf("queue: read waiting turns: %w", err)
	}
	type wait struct{ team, check string }
	var list []wait
	for rows.Next() {
		var w wait
		if err := rows.Scan(&w.team, &w.check); err != nil {
			rows.Close()
			return fmt.Errorf("queue: read waiting turns: %w", err)
		}
		list = append(list, w)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, w := range list {
		if err := settleAwaitsTx(tx, w.team, w.check, now); err != nil {
			return err
		}
	}
	return nil
}
