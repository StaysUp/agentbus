package queue

import "fmt"

// KeyTree is which key made each of a team's keys, the ended ones too: a key that was
// revoked still made what it made, and the keys above it still see that.
type KeyTree struct {
	made map[string]string
	// First is the team's first key, the root made first, revoked or not: whose a thing
	// is that was made before a key was recorded. "" when there is none.
	First string
}

// KeyTree is team's, in one read.
func (q *Queue) KeyTree(team string) (KeyTree, error) {
	t := KeyTree{made: map[string]string{}}
	rows, err := q.rd.Query(`SELECT id, COALESCE(made_by, ''), `+isKeyRow+` FROM api_keys WHERE team = ? ORDER BY created, id`, team)
	if err != nil {
		return KeyTree{}, fmt.Errorf("queue: read keys: %w", err)
	}
	for rows.Next() {
		var id, by string
		var key bool
		if err := rows.Scan(&id, &by, &key); err != nil {
			rows.Close()
			return KeyTree{}, fmt.Errorf("queue: read keys: %w", err)
		}
		t.made[id] = by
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
