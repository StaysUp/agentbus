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
	if _, _, err := As(d, by).SetPolicy(Policy{Forbid: []string{"rm -rf /x"}}, Any); err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.SetPolicy(Policy{Forbid: []string{"own"}}, Any); err != nil {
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
