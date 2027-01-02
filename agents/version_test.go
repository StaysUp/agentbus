package agents

import (
	"errors"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
)

// An agent's write names the version it read (DESIGN_PRINCIPLES.md #23,
// issue #609): an edit or a remove from an old read is refused with
// ErrChanged and changes nothing, so it never undoes a newer edit. Every
// change makes a new version, which a reopen of the database reads back.
func TestAWriteFromAnOldReadIsRefused(t *testing.T) {
	dir := t.TempDir()
	s, db := openAt(t, dir)
	a, err := s.Create(Fields{Name: "Reviewer", Harness: Claude, Access: Subscription, Model: "sonnet", Mode: settings.ModeDirect})
	if err != nil {
		t.Fatal(err)
	}
	if a.Version == 0 {
		t.Fatal("a new agent has version 0")
	}
	read := a.Tag()
	ed := s.As(nil, nil)

	_, first, err := ed.UpdateIf(a.ID, Fields{Name: "Reviewer", Harness: Claude, Access: Subscription, Model: "opus"}, read)
	if err != nil {
		t.Fatal(err)
	}
	if first.Version <= a.Version {
		t.Fatalf("the edit's version %d, want more than %d", first.Version, a.Version)
	}
	rows, _ := db.Agents()
	if _, _, err := ed.UpdateIf(a.ID, Fields{Name: "Reviewer two", Harness: Claude, Access: Subscription, Model: "sonnet"}, read); !errors.Is(err, agentrow.ErrChanged) {
		t.Fatalf("an edit from the old read: %v, want ErrChanged", err)
	}
	if err := ed.RemoveIf(a.ID, read); !errors.Is(err, agentrow.ErrChanged) {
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
	if _, _, err := s2.As(nil, nil).UpdateIf(a.ID, Fields{Name: "Reviewer", Harness: Claude, Access: Subscription}, read); !errors.Is(err, agentrow.ErrChanged) {
		t.Fatalf("an edit from the old read after a reopen: %v, want ErrChanged", err)
	}
	// agentrow.Any replaces whatever is there.
	_, anyEdit, err := s2.As(nil, nil).UpdateIf(a.ID, Fields{Name: "Reviewer", Harness: Claude, Access: Subscription, Model: "haiku"}, agentrow.Any)
	if err != nil || anyEdit.Version <= first.Version {
		t.Fatalf("an edit with Any: %+v %v", anyEdit, err)
	}
	if err := s2.As(nil, nil).RemoveIf(a.ID, anyEdit.Tag()); err != nil {
		t.Fatalf("a remove at the current version: %v", err)
	}
	if _, err := s2.Get(a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after the remove: %v, want ErrNotFound", err)
	}
}

// An agent saved before agents had versions, as 0.8.2 left it, opens whole at
// version 0. Its first edit moves it on, so a version never comes back.
func TestAnAgentFromBeforeVersionsMovesOn(t *testing.T) {
	dir := t.TempDir()
	s, db := openAt(t, dir)
	made, err := s.Create(Fields{Name: "Reviewer", Harness: Claude, Access: Subscription, Model: "sonnet", Mode: settings.ModeDirect})
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	raw, err := queue.OpenFile(filepath.Join(dir, "jobs.db"), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`ALTER TABLE agents DROP COLUMN version`); err != nil {
		t.Fatal(err)
	}
	raw.Close()

	s, _ = openAt(t, dir)
	old, err := s.Get(made.ID)
	if err != nil || old.Version != 0 || old.Name != made.Name || old.Model != made.Model || old.KeyID != made.KeyID {
		t.Fatalf("an agent from before versions: %+v %v, want %+v at version 0", old, err, made)
	}
	ed := s.As(nil, nil)
	_, e, err := ed.UpdateIf(made.ID, Fields{Name: "Reviewer", Harness: Claude, Access: Subscription, Model: "opus"}, old.Tag())
	if err != nil || e.Version <= old.Version {
		t.Fatalf("its first edit: %+v %v, want a version past %d", e, err, old.Version)
	}
	if err := ed.RemoveIf(made.ID, old.Tag()); !errors.Is(err, agentrow.ErrChanged) {
		t.Fatalf("a remove from before the edit: %v, want ErrChanged", err)
	}
	if err := ed.RemoveIf(made.ID, e.Tag()); err != nil {
		t.Fatal(err)
	}
}

// Of several edits made from one read at once, exactly one succeeds: the
// others get ErrChanged, and the agent and its row are that one's.
func TestOneOfManyEditsFromOneReadSucceeds(t *testing.T) {
	s, db := openAt(t, t.TempDir())
	a, err := s.Create(Fields{Name: "Reviewer", Harness: Claude, Access: Subscription, Model: "sonnet", Mode: settings.ModeDirect})
	if err != nil {
		t.Fatal(err)
	}
	made, errs := make([]Agent, 20), make([]error, 20)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range made {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, made[i], errs[i] = s.As(nil, nil).UpdateIf(a.ID, Fields{Name: "Reviewer", Harness: Claude, Access: Subscription, Model: "m-" + strconv.Itoa(i)}, a.Tag())
		}()
	}
	close(start)
	wg.Wait()
	var won []Agent
	for i, err := range errs {
		if err == nil {
			won = append(won, made[i])
		} else if !errors.Is(err, agentrow.ErrChanged) {
			t.Errorf("an edit that lost: %v, want ErrChanged", err)
		}
	}
	if len(won) != 1 {
		t.Fatalf("%d edits from one read succeeded, want 1", len(won))
	}
	if got, err := s.Get(a.ID); err != nil || got.Model != won[0].Model || got.Version != won[0].Version {
		t.Errorf("the agent is %+v %v, want %+v", got, err, won[0])
	}
	if rows, err := db.Agents(); err != nil || len(rows) != 1 || rows[0].Version != won[0].Version {
		t.Errorf("the row is %+v %v, want version %d", rows, err, won[0].Version)
	}
}
