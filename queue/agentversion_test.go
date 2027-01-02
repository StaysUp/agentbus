package queue

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/testwait"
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

// An agent's row counts its own changes: each moves its version on by one, a
// removal too, another agent's never does, and a reopen reads it back. A database made before agents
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

	// A change of another agent leaves this one's count as it is.
	if _, err := q.AddAgent("a_other", json.RawMessage(`{"id":"a_other"}`), policy.Spec{}, agentrow.Change{Keys: []string{"a_other"}}); err != nil {
		t.Fatal(err)
	}
	v1, err := q.SetAgentAt("a_1", json.RawMessage(`{"id":"a_1","model":"opus"}`), agentrow.Change{Keys: []string{"a_1.model"}, If: agentrow.VersionOf(0)})
	if err != nil {
		t.Fatal(err)
	}
	if v0 != 2 || v1 != 1 || rowOf(t, q, "a_1").Version != v1 || rowOf(t, q, "a_other").Version != 1 {
		t.Fatalf("versions %d, then %+v and %+v; want 2, then 1 and 1", v0, rowOf(t, q, "a_1"), rowOf(t, q, "a_other"))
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
	// A removed agent's row stays, so its id is never made again and no version
	// of it comes back.
	if _, err := q.AddAgent("a_1", json.RawMessage(`{"id":"a_1"}`), policy.Spec{}, agentrow.Change{Keys: []string{"a_1"}}); err == nil {
		t.Fatal("a removed agent's id was made again")
	}
	if r := rowOf(t, q, "a_1"); r.Version != v1+1 || r.State != agentrow.Removed {
		t.Fatalf("after its id was asked for again: %+v, want it removed at version %d", r, v1+1)
	}
}

// The compare and the write are one transaction: of many edits based on one
// version, exactly one is made. All of them wait for the database at once, so a
// compare made before the transaction would pass for each.
func TestOneWriteOfAVersionIsMade(t *testing.T) {
	q := keysQueue(t)
	noted := func() (n int) {
		t.Helper()
		if err := q.db.QueryRow(`SELECT COUNT(*) FROM agent_changes`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before, had := rowOf(t, q, "a_1").Version, noted()
	change := agentrow.Change{Keys: []string{"a_1"}, If: agentrow.VersionOf(before)}
	hold, err := q.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	errs := make([]error, 32)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = q.SetAgent("a_1", json.RawMessage(`{"id":"a_1"}`), change)
		}()
	}
	// One waits for the connection, the others behind it.
	testwait.Until(t, "every edit to wait", func() bool { return q.db.gate.queued() == len(errs)-1 })
	if err := hold.Rollback(); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	made := 0
	for _, err := range errs {
		if err == nil {
			made++
		} else if !errors.Is(err, agentrow.ErrChanged) {
			t.Errorf("an edit that lost: %v, want ErrChanged", err)
		}
	}
	if changes, now := noted()-had, rowOf(t, q, "a_1").Version; made != 1 || changes != 1 || now != before+1 {
		t.Fatalf("%d edits were made, %d changes noted and the version is %d; want 1, 1 and %d", made, changes, now, before+1)
	}
}

// A caller who may not change the agent is refused for that, whatever version
// it names: a refusal never says whether a version is the agent's.
func TestAVersionIsComparedForWhoMayChangeTheAgent(t *testing.T) {
	q := keysQueue(t)
	beside, err := q.CreateKey(DefaultTeam, "beside", policy.Spec{}, nil, "h-beside", q.now())
	if err != nil {
		t.Fatal(err)
	}
	at := rowOf(t, q, "a_1").Version
	for _, v := range []agentrow.Version{agentrow.VersionOf(at), agentrow.VersionOf(at + 100)} {
		if err := q.SetAgent("a_1", json.RawMessage(`{}`), agentrow.Change{Asker: byRef(beside.ID), If: v}); !errors.Is(err, ErrNotAbove) {
			t.Errorf("at version %s: %v, want ErrNotAbove", v, err)
		}
	}
}

// SetAgents changes every agent of its list or none: one that is not there leaves the
// others' data, versions and changes as they were.
func TestSetAgentsIsAllOrNothing(t *testing.T) {
	q, err := openRooted(filepath.Join(t.TempDir(), "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	if _, err := q.AddAgent("a_other", json.RawMessage(`{"id":"a_other"}`), policy.Spec{}, agentrow.Change{Keys: []string{"a_other"}}); err != nil {
		t.Fatal(err)
	}
	changes := func() (n int) {
		if err := q.db.QueryRow(`SELECT COUNT(*) FROM agent_changes`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	set := func(ids ...string) (list []AgentData) {
		for _, id := range ids {
			list = append(list, AgentData{ID: id, Data: json.RawMessage(`{"id":"` + id + `","new":1}`), Change: agentrow.Change{Keys: []string{id + ".files"}}})
		}
		return list
	}
	one, other, n := rowOf(t, q, "a_1"), rowOf(t, q, "a_other"), changes()
	if err := q.SetAgents(set("a_1", "a_other", "a_none")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("with one that is not there: %v", err)
	}
	if got := rowOf(t, q, "a_1"); string(got.Data) != string(one.Data) || got.Version != one.Version || changes() != n {
		t.Errorf("after it: %+v with %d changes, want %+v with %d", got, changes(), one, n)
	}
	if err := q.SetAgents(set("a_1", "a_other")); err != nil {
		t.Fatal(err)
	}
	if a, b := rowOf(t, q, "a_1"), rowOf(t, q, "a_other"); a.Version != one.Version+1 || b.Version != other.Version+1 || string(b.Data) != `{"id":"a_other","new":1}` || changes() != n+2 {
		t.Errorf("both set: %+v %+v with %d changes", a, b, changes())
	}
}
