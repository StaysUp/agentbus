// Package queuetest opens a queue for tests as control has it once it started:
// with the person's first key, the root, and with it the built-in agents, so a
// turn that names a harness has a key to act with. Only tests use it.
package queuetest

import (
	"encoding/json"
	"time"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

// Open is queue.Open, with a first key and the agents a test names when the queue
// has had none, and nothing of them due to the record.
func Open(path string, now func() time.Time, owner ids.OwnerID, agents ...string) (*queue.Queue, error) {
	q, err := queue.Open(path, now, owner)
	if err != nil {
		return nil, err
	}
	has, err := q.HasKeys(queue.DefaultTeam)
	if err == nil && !has {
		if _, _, err = q.CreateKey(queue.DefaultTeam, "root", false, policy.Root(), "", "hash-of-the-test-root", q.Now()); err == nil {
			err = Agents(q, agents...)
		}
		if err == nil {
			_, err = q.SettleDue(100, func(queue.Due) error { return nil }, nil)
		}
	}
	if err != nil {
		q.Close()
		return nil, err
	}
	return q, nil
}

// Agents saves a bare agent row for each id, made by the root.
func Agents(q *queue.Queue, ids ...string) error {
	for _, id := range ids {
		if _, err := q.AddAgent(id, json.RawMessage(`{"id":"`+id+`"}`), policy.Spec{}, agentrow.Change{Keys: []string{id}}); err != nil {
			return err
		}
	}
	return nil
}
