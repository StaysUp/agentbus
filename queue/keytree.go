package queue

import "fmt"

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
func (q *Queue) KeyTree(team string) (KeyTree, error) {
	t := KeyTree{made: map[string]string{}, agents: map[string][]string{}}
	rows, err := q.rd.Query(`SELECT id, COALESCE(made_by, ''), `+isKeyRow+`, agent IS NOT NULL FROM api_keys WHERE team = ? ORDER BY created, id`, team)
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
