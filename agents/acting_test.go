package agents

import (
	"encoding/json"
	"testing"
)

// An agent made, changed and removed through As names its actor on each
// settings change (settings.Acting), so the record says who did it.
func TestEditorNamesItsActor(t *testing.T) {
	s, db := openAt(t, t.TempDir())
	by := json.RawMessage(`{"kind":"person","key_id":"key_0123456789abcdef","key_name":"deploy"}`)
	ed := s.As(by)
	a, err := ed.Create(Fields{Name: "builder", Harness: Claude, Access: "subscription", Mode: "copy"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ed.Update(a.ID, Fields{Name: "builder two", Harness: Claude, Access: "subscription", Mode: "copy"}); err != nil {
		t.Fatal(err)
	}
	if err := ed.Remove(a.ID); err != nil {
		t.Fatal(err)
	}
	cs, _, err := db.Changes()
	if err != nil || len(cs) != 3 {
		t.Fatalf("changes: %d %v", len(cs), err)
	}
	for _, c := range cs {
		if string(c.By) != string(by) {
			t.Errorf("change %v by %s, want %s", c.Keys, c.By, by)
		}
	}
}
