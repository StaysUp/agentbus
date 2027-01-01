package queue

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
)

// KeyTree is which key made each of a team's keys, the ended ones too: a key that was
// revoked still made what it made, and the keys above it still see that.
type KeyTree struct {
	made map[string]string
	// agents are the keys of the agents each key made itself.
	agents map[string][]string
	// First is the team's first key, the root made first, revoked or not: whose a thing
	// is that was made before a key was recorded. "" when there is none.
	First string
}

// KeyTree is team's, in one read.
func (q *Queue) KeyTree(team string) (KeyTree, error) { return keyTree(q.rd, team) }

func keyTree(db reader, team string) (KeyTree, error) {
	t := KeyTree{made: map[string]string{}, agents: map[string][]string{}}
	rows, err := db.Query(`SELECT id, COALESCE(made_by, ''), `+isKeyRow+`, agent IS NOT NULL FROM api_keys WHERE team = ? ORDER BY created, id`, team)
	if err != nil {
		return KeyTree{}, fmt.Errorf("queue: read keys: %w", err)
	}
	for rows.Next() {
		var id, by string
		var key, agent bool
		if err := rows.Scan(&id, &by, &key, &agent); err != nil {
			rows.Close()
			return KeyTree{}, fmt.Errorf("queue: read keys: %w", err)
		}
		t.made[id] = by
		if agent {
			t.agents[by] = append(t.agents[by], id)
		}
		if t.First == "" && by == "" && key {
			t.First = id
		}
	}
	if err := closeRows(rows); err != nil {
		return KeyTree{}, fmt.Errorf("queue: read keys: %w", err)
	}
	return t, nil
}

// By is the key that made key id, "" for a root and for one that is not there.
func (t KeyTree) By(id string) string { return t.made[id] }

// Agents are the keys of the agents key id made itself, the ended ones too: each sees what
// id made (policy.Made). None for "", which made nothing. It is not to be changed.
func (t KeyTree) Agents(id string) []string {
	if id == "" {
		return nil
	}
	return t.agents[id]
}

// Up is key id and every key above it, none for one that is not there.
func (t KeyTree) Up(id string) (up []string) {
	for range len(t.made) {
		by, ok := t.made[id]
		if !ok {
			break
		}
		up, id = append(up, id), by
	}
	return up
}

// MachineMade is whose machine is, a removed one too, or nil for one control never
// knew. It belongs to the key it last joined with, and to every key above that one; with
// none recorded, to the first key. Those alone may change it: the agents of that key may
// not, and no line shares a machine yet. This is the one place that says so: the API's
// sight asks it, and so does the transaction that lets a machine in (Join).
func (q *Queue) MachineMade(team string, machine ids.MachineID) (*policy.Made, error) {
	return machineMade(q.rd, team, machine)
}

func machineMade(db reader, team string, machine ids.MachineID) (*policy.Made, error) {
	var key string
	err := db.QueryRow(`SELECT key FROM runners WHERE team = ? AND `+machineCol+` = ? AND ? != ''
		ORDER BY removed IS NOT NULL, created DESC, rowid DESC LIMIT 1`, team, string(machine), string(machine)).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("queue: read runner: %w", err)
	}
	t, err := keyTree(db, team)
	if err != nil {
		return nil, err
	}
	if key == "" {
		key = t.First
	}
	return &policy.Made{Of: t.Up(key)}, nil
}
