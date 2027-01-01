package queue

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/policy"
)

// rowOf is agent id's row in q.
func rowOf(t *testing.T, q *Queue, id string) agentrow.Row {
	t.Helper()
	rows, err := q.Agents()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("no row of agent %s", id)
	return agentrow.Row{}
}

// An agent's row keeps the number of its last change: every change moves it
// on, a removal too, and a reopen reads it back. A database made before agents
// had versions, without the column, as 0.8.2 left it, gets it when opened: its
// agents are whole and read version 0 until their next change.
func TestAgentRowKeepsItsVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.db")
	q, err := openRooted(path, nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	v0, err := q.SetAgentAt("a_1", json.RawMessage(`{"id":"a_1","name":"Old"}`), agentrow.Change{Keys: []string{"a_1.name"}})
	if err != nil {
		t.Fatal(err)
	}
	was, err := q.Agents()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.db.Exec(`ALTER TABLE agents DROP COLUMN version`); err != nil {
		t.Fatal(err)
	}
	q.Close()
	if q, err = openRooted(path, nil, "own_0123456789abcdef"); err != nil {
		t.Fatalf("a database without the agents' version column: %v", err)
	}
	now, err := q.Agents()
	if err != nil || len(now) != len(was) {
		t.Fatalf("%d agents %v, want %d", len(now), err, len(was))
	}
	for i, r := range now {
		if r.Version != 0 || r.ID != was[i].ID || string(r.Data) != string(was[i].Data) || r.State != was[i].State || r.Key != was[i].Key {
			t.Errorf("a row stored before the column: %+v, want %+v at version 0", r, was[i])
		}
	}

	// A change of another agent takes a number too: one count for all.
	if _, err := q.AddAgent("a_other", json.RawMessage(`{"id":"a_other"}`), policy.Spec{}, agentrow.Change{Keys: []string{"a_other"}}); err != nil {
		t.Fatal(err)
	}
	v1, err := q.SetAgentAt("a_1", json.RawMessage(`{"id":"a_1","model":"opus"}`), agentrow.Change{Keys: []string{"a_1.model"}, If: agentrow.VersionOf(0)})
	if err != nil {
		t.Fatal(err)
	}
	if v1 != v0+2 || rowOf(t, q, "a_1").Version != v1 || rowOf(t, q, "a_other").Version != v0+1 {
		t.Fatalf("versions %d, then %+v and %+v; want %d and %d", v0, rowOf(t, q, "a_1"), rowOf(t, q, "a_other"), v0+2, v0+1)
	}
	if err := q.RemoveAgent("a_1", agentrow.Change{Keys: []string{"a_1"}, If: agentrow.VersionOf(v1)}); err != nil {
		t.Fatal(err)
	}
	q.Close()
	if q, err = openRooted(path, nil, "own_0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	if r := rowOf(t, q, "a_1"); r.Version != v1+1 || r.State != agentrow.Removed {
		t.Fatalf("after the removal and a reopen: %+v, want it removed at version %d", r, v1+1)
	}
	// No number comes back after a removal and a reopen.
	if _, v2, err := q.AddAgentAt("a_next", json.RawMessage(`{"id":"a_next"}`), policy.Spec{}, agentrow.Change{Keys: []string{"a_next"}}); err != nil || v2 != v1+2 {
		t.Fatalf("the next agent's version %d %v, want %d", v2, err, v1+2)
	}
}
