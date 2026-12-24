package agents

import (
	"errors"
	"testing"

	"github.com/staysup/agentbus/settings"
)

// An agent's write names the version it read (DESIGN_PRINCIPLES.md #23,
// issue #609): an edit or a remove from an old read is refused with
// ErrChanged and changes nothing, so it never undoes a newer edit. Every
// change makes a new version, which a reopen of the database reads back.
func TestAWriteFromAnOldReadIsRefused(t *testing.T) {
	dir := t.TempDir()
	s, db := openAt(t, dir)
	a, err := s.Create(Fields{Name: "Reviewer", Harness: Claude, Access: Subscription, Model: "sonnet", Mode: settings.ModeCopy})
	if err != nil {
		t.Fatal(err)
	}
	if a.Version == 0 {
		t.Fatal("a new agent has version 0")
	}
	read := a.Tag()
	ed := s.As(nil)

	first, err := ed.UpdateIf(a.ID, Fields{Name: "Reviewer", Harness: Claude, Access: Subscription, Model: "opus"}, read)
	if err != nil {
		t.Fatal(err)
	}
	if first.Version <= a.Version {
		t.Fatalf("the edit's version %d, want more than %d", first.Version, a.Version)
	}
	rows, _ := db.Agents()
	if _, err := ed.UpdateIf(a.ID, Fields{Name: "Reviewer two", Harness: Claude, Access: Subscription, Model: "sonnet"}, read); !errors.Is(err, ErrChanged) {
		t.Fatalf("an edit from the old read: %v, want ErrChanged", err)
	}
	if err := ed.RemoveIf(a.ID, read); !errors.Is(err, ErrChanged) {
		t.Fatalf("a remove from the old read: %v, want ErrChanged", err)
	}
	if got, _ := s.Get(a.ID); got.Model != "opus" || got.Name != "Reviewer" || got.Version != first.Version {
		t.Fatalf("after the refused writes: %+v, want the first edit", got)
	}
	if after, _ := db.Agents(); len(after) != len(rows) || string(after[0].Data) != string(rows[0].Data) || after[0].Version != rows[0].Version {
		t.Fatalf("a refused write reached the database: %+v, was %+v", after, rows)
	}

	// The version survives a reopen, and the old one is still refused.
	s2, _ := openAt(t, dir)
	if got, _ := s2.Get(a.ID); got.Version != first.Version {
		t.Fatalf("after a reopen the version is %d, want %d", got.Version, first.Version)
	}
	if _, err := s2.As(nil).UpdateIf(a.ID, Fields{Name: "Reviewer", Harness: Claude, Access: Subscription}, read); !errors.Is(err, ErrChanged) {
		t.Fatalf("an edit from the old read after a reopen: %v, want ErrChanged", err)
	}
	// settings.Any replaces whatever is there.
	anyEdit, err := s2.As(nil).UpdateIf(a.ID, Fields{Name: "Reviewer", Harness: Claude, Access: Subscription, Model: "haiku"}, settings.Any)
	if err != nil || anyEdit.Version <= first.Version {
		t.Fatalf("an edit with Any: %+v %v", anyEdit, err)
	}
	if err := s2.As(nil).RemoveIf(a.ID, anyEdit.Tag()); err != nil {
		t.Fatalf("a remove at the current version: %v", err)
	}
	if _, err := s2.Get(a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after the remove: %v, want ErrNotFound", err)
	}
}

// A default agent the person never changed is at version 0; its first edit
// moves it on, and its remove makes a version too, so a version never comes
// back for the same id: after a remove the id's row holds a version no
// earlier read had.
func TestADefaultAgentsVersionMovesOn(t *testing.T) {
	dir := t.TempDir()
	s, db := openAt(t, dir)
	d, err := s.Get(Claude)
	if err != nil || d.Version != 0 {
		t.Fatalf("an unchanged default: %+v %v, want version 0", d, err)
	}
	ed := s.As(nil)
	e, err := ed.UpdateIf(Claude, Fields{Name: "Claude Code", Harness: Claude, Access: Subscription, Model: "opus"}, d.Tag())
	if err != nil || e.Version == 0 {
		t.Fatalf("the default's first edit: %+v %v", e, err)
	}
	if err := ed.RemoveIf(Claude, d.Tag()); !errors.Is(err, ErrChanged) {
		t.Fatalf("a remove from before the edit: %v, want ErrChanged", err)
	}
	if err := ed.RemoveIf(Claude, e.Tag()); err != nil {
		t.Fatal(err)
	}
	rows, _ := db.Agents()
	if len(rows) != 1 || !rows[0].Removed || rows[0].Version <= e.Version {
		t.Fatalf("the removed default's row: %+v, want a version past %d", rows, e.Version)
	}
}
