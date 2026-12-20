package settings

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

// A change made through As names its actor, in the same row as the change,
// so the sink hands it on; a change made on the database itself names
// nobody, as AgentBus's own do. A database made before 0.6.16, without the
// actor column, gets it when opened.
func TestActingNamesItsActor(t *testing.T) {
	path := filepath.Join(t.TempDir(), DBFile)
	d, err := OpenDB(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.db.Exec(`ALTER TABLE changes DROP COLUMN actor`); err != nil {
		t.Fatal(err)
	}
	d.Close()
	if d, err = OpenDB(path, nil); err != nil {
		t.Fatalf("a database without the actor column: %v", err)
	}
	defer d.Close()
	by := json.RawMessage(`{"kind":"person","key_id":"key_0123456789abcdef","key_name":"deploy"}`)
	if _, _, err := As(d, by).SetPolicy(Policy{Forbid: []string{"rm -rf /"}}, Any); err != nil {
		t.Fatal(err)
	}
	if err := d.As(by).SetAgent(AgentRow{ID: "a_1", Data: json.RawMessage(`{}`)}, []string{"a_1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SetInstructions("own", Any); err != nil {
		t.Fatal(err)
	}
	cs, _, err := d.Changes()
	if err != nil || len(cs) != 3 {
		t.Fatalf("changes: %d %v", len(cs), err)
	}
	for i, want := range []string{string(by), string(by), ""} {
		if string(cs[i].By) != want {
			t.Errorf("change %d (%s) by %s, want %q", i, cs[i].Setting, cs[i].By, want)
		}
	}
	var got []Change
	d.SetSink(func(c Change) error { got = append(got, c); return nil }, nil)
	if len(got) != 3 || string(got[0].By) != string(by) {
		t.Fatalf("the sink got %+v", got)
	}
}

// The create of an agent made from a package names the package in its
// change, which the sink hands on; every other change names none. A
// database made before 0.7.0, without the package column, gets it when
// opened.
func TestAgentCreateNamesItsPackage(t *testing.T) {
	path := filepath.Join(t.TempDir(), DBFile)
	d, err := OpenDB(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.db.Exec(`ALTER TABLE changes DROP COLUMN package`); err != nil {
		t.Fatal(err)
	}
	d.Close()
	if d, err = OpenDB(path, nil); err != nil {
		t.Fatalf("a database without the package column: %v", err)
	}
	defer d.Close()
	from := json.RawMessage(`{"kind":"agent","package":"test_lead","version":3}`)
	if err := d.SetAgent(AgentRow{ID: "a_1", Data: json.RawMessage(`{"id":"a_1"}`), From: from}, []string{"a_1"}); err != nil {
		t.Fatal(err)
	}
	if err := d.SetAgent(AgentRow{ID: "a_1", Data: json.RawMessage(`{"id":"a_1"}`)}, []string{"a_1.model"}); err != nil {
		t.Fatal(err)
	}
	rows, err := d.Agents()
	if err != nil || len(rows) != 1 || string(rows[0].Data) != `{"id":"a_1"}` || rows[0].From != nil {
		t.Fatalf("rows %+v %v", rows, err)
	}
	cs, _, err := d.Changes()
	if err != nil || len(cs) != 2 || string(cs[0].Package) != string(from) || cs[1].Package != nil {
		t.Fatalf("changes %+v %v", cs, err)
	}
	var got []Change
	d.SetSink(func(c Change) error { got = append(got, c); return nil }, nil)
	if len(got) != 2 || string(got[0].Package) != string(from) || got[1].Package != nil {
		t.Fatalf("the sink got %+v", got)
	}
}
