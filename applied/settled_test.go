package applied

import (
	"testing"
	"time"
)

// Settled is the put-away's rule: nothing appliable past the last successful
// apply, and no update or markers waiting on the next one.
func TestSettled(t *testing.T) {
	var f Fold
	if !f.State().Settled() {
		t.Fatal("a workspace with no changes is settled")
	}
	f.Changed("t1", "cs1", "cp1")
	if f.State().Settled() {
		t.Fatal("an unapplied turn is not settled")
	}
	f.Applied("t1", "cs1", false, nil)
	if f.State().Settled() {
		t.Fatal("a refused apply leaves the turn unapplied")
	}
	f.Applied("t1", "cs1", true, nil)
	if !f.State().Settled() {
		t.Fatal("every turn applied is settled")
	}
	f.Changed("t2", "cs2", "cp2")
	f.Updated(UpdateInForce{From: "theirs", To: "merged", HeadTurn: "t2"}, []string{"t2"}, false, nil)
	if f.State().Settled() {
		t.Fatal("an update in force waits on the next apply")
	}
	f.Discarded(time.Unix(1, 0), nil)
	if !f.State().Settled() {
		t.Fatal("a discard settles the workspace")
	}
}

func TestSettledWithNotKept(t *testing.T) {
	var f Fold
	f.Changed("t1", "cs1", "cp1")
	f.Applied("t1", "cs1", true, nil)
	if !f.State().Settled() {
		t.Fatal("baseline applied workspace must be settled")
	}

	f.NotKept()
	f.Changed("t2", "", "cp1")
	s := f.State()
	if !s.Unkept || s.Settled() {
		t.Fatalf("after NotKept: Unkept=%v Settled=%v, want true/false", s.Unkept, s.Settled())
	}

	var restored Fold
	restored.Restore(s.Snapshot())
	if rs := restored.State(); !rs.Unkept || rs.Settled() {
		t.Fatalf("after Snapshot/Restore: Unkept=%v Settled=%v", rs.Unkept, rs.Settled())
	}

	// Applying t1 does not record or drop the unkept work in the copy.
	f.Applied("t1", "cs1", true, nil)
	if s := f.State(); !s.Unkept || s.Settled() {
		t.Fatalf("after Applied following NotKept: Unkept=%v Settled=%v", s.Unkept, s.Settled())
	}

	// Discarding drops the unkept copy state and settles the workspace.
	f.Discarded(time.Unix(2, 0), nil)
	if s := f.State(); s.Unkept || !s.Settled() {
		t.Fatalf("after Discarded: Unkept=%v Settled=%v", s.Unkept, s.Settled())
	}

	// A later turn with a non-empty changeset captures the copy and clears Unkept.
	f.NotKept()
	f.Changed("t3", "cs3", "cp3")
	if s := f.State(); s.Unkept || s.Settled() {
		t.Fatalf("after t3 Changed: Unkept=%v Settled=%v, want false/false (t3 unapplied)", s.Unkept, s.Settled())
	}
	f.Applied("t3", "cs3", true, nil)
	if !f.State().Settled() {
		t.Fatal("after t3 Applied: workspace must be settled")
	}

	// Closing removes the copy and clears Unkept.
	f.NotKept()
	f.Closed(time.Unix(3, 0))
	if s := f.State(); s.Unkept || !s.Settled() {
		t.Fatalf("after Closed: Unkept=%v Settled=%v", s.Unkept, s.Settled())
	}
}
