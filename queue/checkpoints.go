package queue

// A checkpoint ask: control asks the runner of a running turn to record the
// turn's copy as it is now, and waits for the answer. It is how a workspace
// made from a running turn's own copy (POST /api/v0/workspaces with from and
// no checkpoint, which run_command makes) holds exactly what the copy held at
// that call: the turn is waiting on its own call then, so the copy is its own
// state at that moment (plans/DESIGN_one_writer.md, answered question 6).
//
// It rides the attempt's heartbeat, as a note and a cancel do: the answer to
// the next heartbeat names it, the runner records the checkpoint in the copy's
// private history (never in its files), and its next heartbeat says which
// checkpoint holds it, or that none could be taken. Control keeps the ask here
// only while it is answered; the checkpoint it names is recorded on the
// workspace made from it (workspace.created's made_from).

import (
	"database/sql"
	"errors"
	"fmt"
)

const checkpointAsksSchema = `
-- A checkpoint asked of a running turn's runner (checkpoints.go): turn is the
-- turn, name the checkpoint asked for; taken, once answered, the checkpoint
-- that holds the copy, or error why none was taken.
CREATE TABLE IF NOT EXISTS checkpoint_asks (
	id      TEXT PRIMARY KEY,
	team    TEXT NOT NULL REFERENCES teams(id),
	turn    TEXT NOT NULL,
	name    TEXT NOT NULL,
	created INTEGER NOT NULL,
	taken   TEXT,
	error   TEXT
);
CREATE INDEX IF NOT EXISTS checkpoint_asks_turn ON checkpoint_asks(turn, taken, error);
`

// CheckpointAsk is one ask, as a runner gets it: the checkpoint's name.
type CheckpointAsk struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// CheckpointTaken is a runner's answer to an ask: the checkpoint that holds
// the copy now (the name asked for, or the latest when nothing changed since
// it), or Error, why none could be taken.
type CheckpointTaken struct {
	ID         string `json:"id"`
	Checkpoint string `json:"checkpoint,omitempty"`
	Error      string `json:"error,omitempty"`
}

// ErrTurnNotRunning: a checkpoint was asked of a turn no runner runs now.
var ErrTurnNotRunning = errors.New("queue: the turn is not running")

// AskCheckpoint asks the runner of team's running turn for a checkpoint of
// its copy now, and returns the ask's id. A turn that is not running is
// ErrTurnNotRunning.
func (q *Queue) AskCheckpoint(team, turn string) (string, error) {
	id := NewID("cpa_")
	err := q.tx(func(tx *sql.Tx) error {
		if err := live(tx, team, []string{turn}); err != nil {
			return err
		}
		var state string
		err := tx.QueryRow(`SELECT a.state FROM attempts a JOIN jobs j ON j.attempt = a.id
			WHERE j.turn = ? AND j.team = ? AND j.kind = ?`, turn, team, KindTurn).Scan(&state)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && state != Running) {
			return ErrTurnNotRunning
		}
		if err != nil {
			return fmt.Errorf("queue: read attempt: %w", err)
		}
		if _, err := tx.Exec(`INSERT INTO checkpoint_asks(id, team, turn, name, created) VALUES(?,?,?,?,?)`,
			id, team, turn, "cp_"+id[len("cpa_"):], nanos(q.now())); err != nil {
			return fmt.Errorf("queue: write checkpoint ask: %w", err)
		}
		return nil
	})
	return id, err
}

// AttemptCheckpoints are the asks of the current attempt's turn not answered
// yet, oldest first, for its heartbeat answers.
func (q *Queue) AttemptCheckpoints(runnerID, attemptID string, number int) ([]CheckpointAsk, error) {
	var out []CheckpointAsk
	err := q.tx(func(tx *sql.Tx) error {
		_, j, err := current(tx, q.txNow(), runnerID, attemptID, number)
		if err != nil || j.Kind != KindTurn {
			return err
		}
		rows, err := tx.Query(`SELECT id, name FROM checkpoint_asks WHERE team = ? AND turn = ? AND taken IS NULL AND error IS NULL
			ORDER BY created, id`, j.Team, j.Turn)
		if err != nil {
			return fmt.Errorf("queue: read checkpoint asks: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var a CheckpointAsk
			if err := rows.Scan(&a.ID, &a.Name); err != nil {
				return fmt.Errorf("queue: read checkpoint asks: %w", err)
			}
			out = append(out, a)
		}
		return rows.Err()
	})
	return out, err
}

// CheckpointsTaken records the current attempt's answers to its turn's asks.
// An answer to another turn's ask, or to one already answered, changes
// nothing.
func (q *Queue) CheckpointsTaken(runnerID, attemptID string, number int, taken []CheckpointTaken) error {
	if len(taken) == 0 {
		return nil
	}
	return q.tx(func(tx *sql.Tx) error {
		_, j, err := current(tx, q.txNow(), runnerID, attemptID, number)
		if err != nil {
			return err
		}
		for _, t := range taken {
			var cp, why any
			switch {
			case t.Error != "":
				why = t.Error
			case t.Checkpoint != "":
				cp = t.Checkpoint
			default:
				continue
			}
			if _, err := tx.Exec(`UPDATE checkpoint_asks SET taken = ?, error = ? WHERE id = ? AND team = ? AND turn = ?
				AND taken IS NULL AND error IS NULL`, cp, why, t.ID, j.Team, j.Turn); err != nil {
				return fmt.Errorf("queue: write checkpoint ask: %w", err)
			}
		}
		return nil
	})
}

// CheckpointAnswer is an ask's answer so far: done once the runner answered,
// with the checkpoint, or Error. A turn that ended before its runner answered
// is answered with ErrTurnNotRunning's words.
func (q *Queue) CheckpointAnswer(team, id string) (done bool, checkpoint, why string, err error) {
	var taken, failed sql.NullString
	var turn string
	err = q.db.QueryRow(`SELECT turn, taken, error FROM checkpoint_asks WHERE id = ? AND team = ?`, id, team).Scan(&turn, &taken, &failed)
	if errors.Is(err, sql.ErrNoRows) {
		return false, "", "", ErrNotFound
	}
	if err != nil {
		return false, "", "", fmt.Errorf("queue: read checkpoint ask: %w", err)
	}
	switch {
	case taken.Valid:
		return true, taken.String, "", nil
	case failed.Valid:
		return true, "", failed.String, nil
	}
	var state string
	if err := q.db.QueryRow(`SELECT a.state FROM attempts a JOIN jobs j ON j.attempt = a.id WHERE j.turn = ? AND j.team = ?`,
		turn, team).Scan(&state); err != nil || state != Running {
		return true, "", ErrTurnNotRunning.Error(), nil
	}
	return false, "", "", nil
}
