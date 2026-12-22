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

// NothingToApply holds only when every turn started since the last discard or
// close was applied or recorded a whole count of zero files: a turn that ended
// with no count (failed, its runner lost, its changes refused) may have left
// work, though the state is settled. A restored snapshot names no starts, so
// it is not known to hold nothing; a discard resets the copy.
func TestNothingToApplyNeedsACountForEveryStartedTurn(t *testing.T) {
	var f Fold
	f.Started("t1")
	if s := f.State(); !s.Settled() || s.NothingToApply() {
		t.Fatalf("a started turn with no turn.changed: settled %v, nothing %v, want settled and not nothing", s.Settled(), s.NothingToApply())
	}
	f.Changed("t1", "", "c1")
	f.Files("t1", 3)
	if f.State().NothingToApply() {
		t.Fatal("a turn with three files and no changeset reads as nothing to apply")
	}
	var g Fold
	g.Started("t1")
	g.Changed("t1", "cs1", "c1")
	g.Files("t1", 0)
	g.Started("t2")
	g.Changed("t2", "cs2", "c2")
	g.Files("t2", 0)
	if !g.State().NothingToApply() {
		t.Fatal("two turns of zero files read as something to apply")
	}
	g.Applied("t1", "cs1", true, nil)
	g.Started("t3")
	if g.State().NothingToApply() {
		t.Fatal("a later started turn with no count reads as nothing to apply")
	}
	g.Discarded(time.Now(), []string{"t2"})
	if !g.State().NothingToApply() {
		t.Fatal("after a discard the copy holds earlier turns' work")
	}
	var h Fold
	h.Restore(g.State().Snapshot())
	if h.State().NothingToApply() {
		t.Fatal("a restored snapshot reads as nothing to apply")
	}
}
