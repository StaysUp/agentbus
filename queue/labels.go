package queue

// A machine's labels set through the API (step 1 of the package labels,
// decided 2026-12-29): whoever installed a thing on a machine says so with a
// label, a name or name@version such as claude@2.1.358, and each set and each
// removal is a fact of the record that says who did it (runner.label_set,
// runner.label_removed; due.go).
//
// They hang on the machine's id, never on a sign-in, so a restarted runner and
// a machine that signs in again keep them. A runner's -labels stays on its own
// row (runners.labels), which each beat replaces: a beat never reaches a label
// set here. A job's labels match what either holds (hasLabel, caps.go).
//
// A row is one label set, from its set to its removal, which stays on the row
// as a key's revocation does on the key's: the row's id fixes both events'.
//
// Prior art: Kubernetes keeps a node's labels on the node object, set through
// its API by whoever manages the node, and the kubelet's own --node-labels
// beside them; Buildkite and GitHub Actions take an agent's tags only from the
// agent. Ours keeps both, apart, so the runner's flag cannot undo an API set.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// labelsSchema makes the table of labels set through the API.
const labelsSchema = `
CREATE TABLE IF NOT EXISTS machine_labels (
	id            TEXT PRIMARY KEY,
	team          TEXT NOT NULL REFERENCES teams(id),
	machine       TEXT NOT NULL,
	label         TEXT NOT NULL,
	set_at        INTEGER NOT NULL,
	set_actor     TEXT NOT NULL DEFAULT '',
	set_due       INTEGER,
	removed       INTEGER,
	removed_actor TEXT NOT NULL DEFAULT '',
	removed_due   INTEGER
);
CREATE UNIQUE INDEX IF NOT EXISTS machine_labels_held ON machine_labels(team, machine, label) WHERE removed IS NULL;
`

// MaxSetLabels bounds the labels set through the API on one machine.
const MaxSetLabels = 64

var (
	// ErrLabelNotSet: no label of that name is set on the machine through
	// the API.
	ErrLabelNotSet = errors.New("queue: no such label is set on the machine")
	// ErrTooManyLabels: the machine holds MaxSetLabels set through the API.
	ErrTooManyLabels = errors.New("queue: the machine holds the most labels set through the API")
)

// setLabelsCol is, in SQL, the labels set on the machine of the runners row
// read (FROM runners, unaliased) as a JSON array, sorted.
const setLabelsCol = `(SELECT json_group_array(label) FROM (SELECT ml.label FROM machine_labels ml
	WHERE ml.team = runners.team AND ml.removed IS NULL AND ml.machine = ` + machineCol + ` ORDER BY ml.label))`

// SetLabelBy sets label on machine (its id, con_ and 16 hex digits), asked
// by by, whom actor names for the record (its by, in JSON). A label already
// set changes nothing and records nothing. It answers the machine's row;
// ErrBadState for a label of another shape, ErrNotFound for no such
// machine, ErrTooManyLabels past MaxSetLabels.
func (q *Queue) SetLabelBy(team, machine, label string, by *By, actor json.RawMessage) (Runner, error) {
	if !LabelOK(label) {
		return Runner{}, ErrBadState
	}
	now := q.now()
	err := q.tx(func(tx *sql.Tx) error {
		if err := q.askerLive(tx, team, by); err != nil {
			return err
		}
		if _, err := machineRowTx(tx, team, machine); err != nil {
			return err
		}
		var held, has int
		if err := tx.QueryRow(`SELECT COUNT(*), COALESCE(SUM(label = ?), 0) FROM machine_labels WHERE team = ? AND machine = ? AND removed IS NULL`,
			label, team, machine).Scan(&held, &has); err != nil {
			return fmt.Errorf("queue: read labels: %w", err)
		}
		switch {
		case has > 0:
			return nil
		case held >= MaxSetLabels:
			return ErrTooManyLabels
		}
		if _, err := tx.Exec(`INSERT INTO machine_labels(id, team, machine, label, set_at, set_actor, set_due) VALUES (?, ?, ?, ?, ?, ?, `+nextDue+`)`,
			NewID("lbl_"), team, machine, label, nanos(now), string(actor)); err != nil {
			return fmt.Errorf("queue: write label: %w", err)
		}
		return nil
	})
	if err != nil {
		return Runner{}, err
	}
	q.tell()
	q.wake() // a job that asks for the label may start
	return q.Machine(team, machine)
}

// RemoveLabelBy removes label, set through the API, from machine, asked by
// by, whom actor names for the record. It answers the machine's row;
// ErrBadState for a label of another shape, ErrNotFound for no such machine,
// ErrLabelNotSet when the label is not set
// there through the API (a runner's -labels is its runner's own).
func (q *Queue) RemoveLabelBy(team, machine, label string, by *By, actor json.RawMessage) (Runner, error) {
	if !LabelOK(label) {
		return Runner{}, ErrBadState
	}
	now := q.now()
	err := q.tx(func(tx *sql.Tx) error {
		if err := q.askerLive(tx, team, by); err != nil {
			return err
		}
		if _, err := machineRowTx(tx, team, machine); err != nil {
			return err
		}
		res, err := tx.Exec(`UPDATE machine_labels SET removed = ?, removed_actor = ?, removed_due = `+nextDue+`
			WHERE team = ? AND machine = ? AND label = ? AND removed IS NULL`, nanos(now), string(actor), team, machine, label)
		if err != nil {
			return fmt.Errorf("queue: write label: %w", err)
		}
		if n, err := res.RowsAffected(); err != nil {
			return fmt.Errorf("queue: write label: %w", err)
		} else if n == 0 {
			return ErrLabelNotSet
		}
		return nil
	})
	if err != nil {
		return Runner{}, err
	}
	q.tell()
	return q.Machine(team, machine)
}

// dueLabel fills d's set or removal of a label: the machine, the label, when
// and who.
func (q *Queue) dueLabel(d *Due) error {
	at, actor := "set_at", "set_actor"
	if d.What == DueLabelRemoved {
		at, actor = "COALESCE(removed, 0)", "removed_actor"
	}
	var by string
	if err := q.rd.QueryRow(`SELECT machine, label, `+at+`, `+actor+` FROM machine_labels WHERE id = ?`, d.ID).Scan(&d.Machine, &d.Label, &d.At, &by); err != nil {
		return err
	}
	d.Actor = json.RawMessage(by)
	return nil
}
