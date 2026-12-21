package settings

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

// An agent's row keeps the settings version its last change made: every
// change moves it on, a remove too, and a reopen reads it back. A database
// made before 0.7.1, without the agents' version column, gets it when
// opened, and its rows read version 0 until their next change.
func TestAgentRowKeepsItsVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), DBFile)
	d, err := OpenDB(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.SetAgentAt(AgentRow{ID: "a_old", Data: json.RawMessage(`{"id":"a_old"}`)}, []string{"a_old"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.db.Exec(`ALTER TABLE agents DROP COLUMN version`); err != nil {
		t.Fatal(err)
	}
	d.Close()
	if d, err = OpenDB(path, nil); err != nil {
		t.Fatalf("a database without the agents' version column: %v", err)
	}
	if rows, err := d.Agents(); err != nil || len(rows) != 1 || rows[0].Version != 0 {
		t.Fatalf("a row stored before the column: %+v %v, want version 0", rows, err)
	}
	// A policy change moves the settings version on as well: an agent's
	// version is the settings version, never a count of its own.
	if _, _, err := d.SetPolicy(Policy{Forbid: []string{"rm -rf /"}}, Any); err != nil {
		t.Fatal(err)
	}
	v1, err := d.SetAgentAt(AgentRow{ID: "a_old", Data: json.RawMessage(`{"id":"a_old","model":"opus"}`)}, []string{"a_old.model"})
	if err != nil {
		t.Fatal(err)
	}
	v2, err := d.As(nil).SetAgentAt(AgentRow{ID: "a_old", Removed: true, Data: json.RawMessage(`{"removed_by":"person"}`)}, []string{"a_old"})
	if err != nil {
		t.Fatal(err)
	}
	in, _ := d.Info()
	if v1 != 3 || v2 != 4 || in.Version != v2 {
		t.Fatalf("versions %d then %d, settings version %d; want 3, 4, 4", v1, v2, in.Version)
	}
	d.Close()
	if d, err = OpenDB(path, nil); err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if rows, err := d.Agents(); err != nil || len(rows) != 1 || rows[0].Version != v2 || !rows[0].Removed {
		t.Fatalf("after a reopen: %+v %v, want the remove's version %d", rows, err, v2)
	}
}
