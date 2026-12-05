package applied

import (
	"reflect"
	"testing"
	"time"
)

func turnsOf(s State) []string {
	out := []string{}
	for _, t := range s.Turns {
		out = append(out, t.Turn)
	}
	return out
}

func TestCloseResetsTheWholeCopyState(t *testing.T) {
	var f Fold
	f.Changed("t1", "cs1", "cp1")
	f.Applied("t1", "", "cs1", true, nil)
	f.Updated(UpdateInForce{From: "theirs", To: "merged", TheirsCheckpoint: "tcp", MergedCheckpoint: "mcp"}, nil, nil, true, nil)
	when := time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)
	f.Closed(when)
	s := f.State()
	if s.Head() != "" || s.Mark != -1 || s.Applied || s.AppliedTo != "" || s.AppliedTurn != "" || s.Update != nil || s.Markers || s.DiscardedAt != nil || s.Changed("t1") || s.CheckpointOf("cs1") != "" || s.CheckpointOf("merged") != "" || s.ClosedAt == nil {
		t.Fatalf("state after close: %+v", s)
	}
	var restored Fold
	restored.Restore(s.Snapshot())
	if got := restored.State(); got.ClosedAt == nil || !got.ClosedAt.Equal(when) || got.Mark != -1 {
		t.Fatalf("snapshot: %+v", got)
	}
	restored.Opened()
	if got := restored.State(); got.ClosedAt != nil || got.Head() != "" {
		t.Fatalf("reopened: %+v", got)
	}
	restored.Changed("t2", "cs2", "cp2")
	if got := restored.State(); got.Head() != "t2" || got.AppliedTo != "" || got.Update != nil {
		t.Fatalf("new copy: %+v", got)
	}
}

// The appliable turns are the ones with a changeset, minus what a discard
// dropped and an update folded; the mark is the furthest successful apply.
func TestFoldAppliableAndMark(t *testing.T) {
	var f Fold
	if s := f.State(); s.Mark != -1 || s.Head() != "" || s.Applied {
		t.Fatalf("empty: %+v", s)
	}
	f.Changed("t1", "cs1", "cp1")
	f.Changed("t2", "", "cp2") // its changeset could not be kept
	f.Changed("t3", "cs3", "cp3")
	s := f.State()
	if got := turnsOf(s); !reflect.DeepEqual(got, []string{"t1", "t3"}) || s.Head() != "t3" {
		t.Fatalf("turns %v head %q", got, s.Head())
	}
	if s.Changed("t2") || !s.Changed("t1") {
		t.Fatalf("changed: t1 %v t2 %v", s.Changed("t1"), s.Changed("t2"))
	}

	f.Applied("t3", "", "cs3", false, nil) // refused: moves nothing
	if s := f.State(); s.Mark != -1 || s.Applied {
		t.Fatalf("after a refusal: %+v", s)
	}
	f.Applied("t1", "", "cs1", true, nil)
	if s := f.State(); s.Mark != 0 || s.AppliedTurn != "t1" || s.AppliedTo != "cs1" {
		t.Fatalf("after apply t1: mark %d applied %q to %q", s.Mark, s.AppliedTurn, s.AppliedTo)
	}

	when := time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)
	f.Discarded(when, []string{"t3"})
	s = f.State()
	if got := turnsOf(s); !reflect.DeepEqual(got, []string{"t1"}) || s.Mark != 0 || s.DiscardedAt == nil {
		t.Fatalf("after discard: turns %v mark %d discarded %v", got, s.Mark, s.DiscardedAt)
	}
	// A dropped turn still names its checkpoint: a reset point may be it.
	if !s.Changed("t3") || s.CheckpointOf("cs3") != "cp3" {
		t.Fatalf("dropped t3: changed %v checkpoint %q", s.Changed("t3"), s.CheckpointOf("cs3"))
	}
	// Any apply, refused too, ends the discard's standing.
	f.Applied("t1", "", "", false, nil)
	if s := f.State(); s.DiscardedAt != nil {
		t.Fatalf("discarded_at after a later apply: %v", s.DiscardedAt)
	}
}

// A clean update folds the unapplied turns but its head, sets the folder's
// baseline until a successful apply or a discard, and a merge's markers last
// until then too, through a later plain update.
func TestFoldUpdate(t *testing.T) {
	var f Fold
	f.Changed("t1", "cs1", "cp1")
	f.Changed("t2", "cs2", "cp2")
	f.Updated(UpdateInForce{From: "theirs", To: "merged", HeadTurn: "t2", TheirsCheckpoint: "tcp", MergedCheckpoint: "mcp"}, nil, []string{"t1"}, true, nil)
	s := f.State()
	if got := turnsOf(s); !reflect.DeepEqual(got, []string{"t2"}) || s.Update == nil || s.Update.HeadTurn != "t2" || !s.Markers {
		t.Fatalf("after update: turns %v update %+v markers %v", got, s.Update, s.Markers)
	}
	if s.CheckpointOf("merged") != "mcp" || s.CheckpointOf("theirs") != "tcp" || s.CheckpointOf("cs2") != "cp2" || s.CheckpointOf("") != "" {
		t.Fatal("checkpoints")
	}
	f.Updated(UpdateInForce{From: "theirs2", To: "merged2", HeadTurn: "t2", TheirsCheckpoint: "tcp2", MergedCheckpoint: "mcp2"}, nil, nil, false, nil)
	if s := f.State(); !s.Markers || s.Update.From != "theirs2" {
		t.Fatalf("a later plain update: markers %v update %+v", s.Markers, s.Update)
	}
	f.Applied("t2", "", "merged2", true, nil)
	if s := f.State(); s.Update != nil || s.Markers || s.Mark != 0 {
		t.Fatalf("after apply: update %+v markers %v mark %d", s.Update, s.Markers, s.Mark)
	}
}

// A snapshot stands for every outcome before it: a fold restored from it
// answers as the fold it was taken from, and later outcomes add to it.
func TestFoldSnapshotRoundTrip(t *testing.T) {
	var f Fold
	f.Changed("t1", "cs1", "cp1")
	f.Changed("t2", "cs2", "cp2")
	f.Changed("t3", "cs3", "cp3")
	f.Applied("t1", "", "cs1", true, nil)
	f.Discarded(time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC), []string{"t3"})
	f.Updated(UpdateInForce{From: "theirs", To: "merged", HeadTurn: "t2", TheirsCheckpoint: "tcp", MergedCheckpoint: "mcp"}, nil, nil, true, nil)
	want := f.State()

	var g Fold
	g.Changed("t0", "cs0", "cp0") // replaced by the snapshot
	g.Restore(want.Snapshot())
	got := g.State()
	if !reflect.DeepEqual(got.Snapshot(), want.Snapshot()) || got.Index("t0") != -1 {
		t.Fatalf("restored %+v, want %+v", got.Snapshot(), want.Snapshot())
	}
	if !got.Changed("t3") || got.CheckpointOf("merged") != "mcp" || got.CheckpointOf("cs3") != "cp3" || got.Mark != 0 {
		t.Fatalf("restored lookups: changed t3 %v merged %q cs3 %q mark %d", got.Changed("t3"), got.CheckpointOf("merged"), got.CheckpointOf("cs3"), got.Mark)
	}
	g.Changed("t4", "cs4", "cp4")
	g.Applied("t4", "", "merged2", true, nil)
	if s := g.State(); s.Head() != "t4" || s.Mark != 2 || s.Update != nil || s.Markers {
		t.Fatalf("after the snapshot: head %q mark %d update %+v markers %v", s.Head(), s.Mark, s.Update, s.Markers)
	}
	// A turn given again is the same turn.
	g.Changed("t4", "cs4", "cp4")
	if s := g.State(); len(s.Turns) != 3 {
		t.Fatalf("turns %+v", s.Turns)
	}
}

// The paths an update's write left as they were stand until a successful
// apply or a discard, as a merge's markers do; a path left again holds what
// the later update left; and a snapshot keeps them.
func TestFoldLeft(t *testing.T) {
	var f Fold
	f.Changed("t1", "cs1", "cp1")
	f.Updated(UpdateInForce{From: "theirs", To: "merged", HeadTurn: "t1", MergedCheckpoint: "u1"}, nil, nil, true,
		[]LeftFile{{Path: "cache"}, {Path: "a.txt", Hash: "h1"}})
	f.Updated(UpdateInForce{From: "theirs2", To: "merged2", HeadTurn: "t1", MergedCheckpoint: "u2"}, nil, nil, false,
		[]LeftFile{{Path: "a.txt", Hash: "h2"}})
	want := []LeftFile{{Path: "cache", Update: "u1"}, {Path: "a.txt", Hash: "h2", Update: "u2"}}
	if s := f.State(); !reflect.DeepEqual(s.Left, want) || s.Settled() {
		t.Fatalf("left %+v, want %+v, and not settled", s.Left, want)
	}
	var g Fold
	g.Restore(f.State().Snapshot())
	if s := g.State(); !reflect.DeepEqual(s.Left, want) || !s.Markers {
		t.Fatalf("after a snapshot: left %+v, markers %v", s.Left, s.Markers)
	}
	planned := f.State().Against()
	f.Applied("t1", "", "merged", false, &planned)
	if s := f.State(); len(s.Left) != 2 {
		t.Fatalf("after a refused apply: left %+v, want them kept", s.Left)
	}
	f.Applied("t1", "", "merged", true, &planned)
	if s := f.State(); s.Left != nil || s.Markers || s.Update != nil {
		t.Fatalf("after an apply: left %+v, markers %v, update %+v", s.Left, s.Markers, s.Update)
	}
	h := g
	planned = g.State().Against()
	h.Applied("t1", "", "merged", true, &planned)
	if s := h.State(); s.Left != nil || s.Markers {
		t.Fatalf("after an apply planned from a snapshot: left %+v, markers %v", s.Left, s.Markers)
	}
	g.Discarded(time.Unix(1, 0), nil)
	if s := g.State(); s.Left != nil {
		t.Fatalf("after a discard: left %+v", s.Left)
	}
}

// beforeApply is a workspace whose turn t2 is planned for an apply while t3
// runs: t1's update u1 (markers, a.txt and b.txt left) is in force at the
// plan. It answers the fold and what the apply was planned against.
func beforeApply(t *testing.T) (*Fold, Against) {
	t.Helper()
	f := &Fold{}
	f.Changed("t1", "cs1", "cp1")
	f.Updated(UpdateInForce{From: "theirs1", To: "merged1", HeadTurn: "t1", MergedCheckpoint: "u1"}, nil, []string{"t1"}, true,
		[]LeftFile{{Path: "a.txt", Hash: "h1"}, {Path: "b.txt", Hash: "hb"}})
	f.Changed("t2", "cs2", "cp2")
	return f, f.State().Against()
}

// One rule for an apply that ends after another turn's update was recorded
// (review rounds 2026-11-30): a successful apply resolves only what it was
// planned against. Each case below is a finding of those rounds, and each
// failed while the apply cleared the field whole.
func TestFoldApplyResolvesOnlyWhatItWasPlannedAgainst(t *testing.T) {
	// t3's update u2, recorded after the plan.
	u2 := UpdateInForce{From: "theirs2", To: "merged2", HeadTurn: "t3", MergedCheckpoint: "u2"}

	t.Run("a path left after the plan stays", func(t *testing.T) {
		// P2 of 9fbb89f's round: the apply cleared t3's left path, so the
		// next apply wrote the copy's stale content as the session's work.
		f, planned := beforeApply(t)
		f.Updated(u2, nil, []string{"t2"}, false, []LeftFile{{Path: "c.txt", Hash: "hc"}, {Path: "a.txt", Hash: "h2"}})
		f.Changed("t3", "cs3", "cp3")
		f.Applied("t2", "", "merged1", true, &planned)
		want := []LeftFile{{Path: "c.txt", Hash: "hc", Update: "u2"}, {Path: "a.txt", Hash: "h2", Update: "u2"}}
		if s := f.State(); !reflect.DeepEqual(s.Left, want) {
			t.Fatalf("left %+v, want %+v", s.Left, want)
		}
	})
	t.Run("a path left again with the same content stays", func(t *testing.T) {
		// CodeRabbit: u2 leaves b.txt holding hb, as u1 did; the entry the
		// apply checked was u1's, so u2's still blocks.
		f, planned := beforeApply(t)
		f.Updated(u2, nil, []string{"t2"}, false, []LeftFile{{Path: "b.txt", Hash: "hb"}})
		f.Applied("t2", "", "merged1", true, &planned)
		want := []LeftFile{{Path: "b.txt", Hash: "hb", Update: "u2"}}
		if s := f.State(); !reflect.DeepEqual(s.Left, want) {
			t.Fatalf("left %+v, want %+v", s.Left, want)
		}
	})
	t.Run("markers left after the plan stay", func(t *testing.T) {
		// CodeRabbit and Fable: u2 left conflict markers; the apply cleared
		// them, so the next apply did not check for them.
		f, planned := beforeApply(t)
		f.Updated(u2, nil, []string{"t2"}, true, nil)
		f.Applied("t2", "", "merged1", true, &planned)
		if s := f.State(); !s.Markers || s.Settled() {
			t.Fatalf("markers %v after the apply, want u2's to stand", s.Markers)
		}
	})
	t.Run("an update in force after the plan stays", func(t *testing.T) {
		// Fable: the apply dropped u2 from force, so the next apply started
		// from the applied changeset, not the folder as u2 read it.
		f, planned := beforeApply(t)
		f.Updated(u2, nil, []string{"t2"}, false, nil)
		f.Changed("t3", "cs3", "cp3")
		f.Applied("t2", "", "merged1", true, &planned)
		if s := f.State(); s.Update == nil || s.Update.ID() != "u2" {
			t.Fatalf("update in force %+v, want u2", s.Update)
		}
	})
	t.Run("what it was planned against goes", func(t *testing.T) {
		f, planned := beforeApply(t)
		f.Applied("t2", "", "merged1", true, &planned)
		if s := f.State(); s.Update != nil || s.Markers || s.Left != nil || !s.Settled() {
			t.Fatalf("after the apply: update %+v, markers %v, left %+v", s.Update, s.Markers, s.Left)
		}
	})
	t.Run("an apply recorded before 0.6.10 resolves all", func(t *testing.T) {
		// Fable P3: its event names nothing it was planned against.
		f, _ := beforeApply(t)
		f.Updated(u2, nil, []string{"t2"}, true, []LeftFile{{Path: "c.txt"}})
		f.Applied("t2", "", "merged1", true, nil)
		if s := f.State(); s.Update != nil || s.Markers || s.Left != nil {
			t.Fatalf("after an older apply: update %+v, markers %v, left %+v", s.Update, s.Markers, s.Left)
		}
	})
}

// A turn's update is recorded when the turn ends, so an apply made while it
// ran comes before it in the record, though the folder holds that apply's
// files on top of what the update read (#211). The update keeps the write, and
// the next apply's baseline is the folder as the update read it with it on top.
func TestUpdateRecordedAfterAnApplyKeepsTheWrite(t *testing.T) {
	var f Fold
	f.Changed("t1", "cs1", "cp1")
	asked := "" // the turn first asked when nothing was applied
	f.Applied("t1", "", "cs1", true, &Against{})
	f.Updated(UpdateInForce{From: "read", To: "merged", TheirsCheckpoint: "tcp", MergedCheckpoint: "mcp"}, &asked, nil, false, nil)
	u := f.State().Update
	if u == nil || len(u.Over) != 1 || u.Over[0] != (Write{To: "cs1"}) {
		t.Fatalf("update in force: %+v, want the apply of cs1 on top", u)
	}
	if u.TheirsCheckpoint != "" {
		t.Errorf("theirs checkpoint %q: no checkpoint holds the folder as it is", u.TheirsCheckpoint)
	}
	if got := f.State().CheckpointOf("read"); got != "tcp" {
		t.Errorf("checkpoint of the folder as read: %q, want tcp", got)
	}
	// The apply planned against it writes the turn and leaves the folder as
	// that changeset holds it.
	f.Changed("t2", "cs2", "cp2")
	planned := f.State().Against()
	f.Applied("t2", "read", "cs2", true, &planned)
	if s := f.State(); s.Update != nil || s.AppliedTo != "cs2" {
		t.Fatalf("after applying t2: %+v", s)
	}
}

// An update whose turn asked after the last apply has nothing on top.
func TestUpdateAskedAfterTheLastApplyHasNoWrite(t *testing.T) {
	var f Fold
	f.Changed("t1", "cs1", "cp1")
	f.Applied("t1", "", "cs1", true, &Against{})
	asked := "cp1"
	f.Updated(UpdateInForce{From: "read", To: "merged", TheirsCheckpoint: "tcp", MergedCheckpoint: "mcp"}, &asked, nil, false, nil)
	u := f.State().Update
	if u == nil || len(u.Over) != 0 || u.TheirsCheckpoint != "tcp" {
		t.Fatalf("update in force: %+v, want no write on top and its checkpoint", u)
	}
}

// An update with no base (written before 0.6.12) is as it was.
func TestUpdateWithoutAskedBaseHasNoWrite(t *testing.T) {
	var f Fold
	f.Changed("t1", "cs1", "cp1")
	f.Applied("t1", "", "cs1", true, &Against{})
	f.Updated(UpdateInForce{From: "read", To: "merged", TheirsCheckpoint: "tcp", MergedCheckpoint: "mcp"}, nil, nil, false, nil)
	if u := f.State().Update; u == nil || len(u.Over) != 0 || u.TheirsCheckpoint != "tcp" {
		t.Fatalf("update in force: %+v", u)
	}
}

// Only the applies made after the turn asked are on top: the one before was
// in the folder the update read.
func TestUpdateKeepsOnlyTheWritesAfterItsAsk(t *testing.T) {
	var f Fold
	f.Changed("t1", "cs1", "cp1")
	f.Changed("t2", "cs2", "cp2")
	f.Applied("t1", "", "cs1", true, &Against{})
	asked := "cp1"
	f.Applied("t2", "cs1", "cs2", true, &Against{})
	f.Updated(UpdateInForce{From: "read", To: "merged", TheirsCheckpoint: "tcp", MergedCheckpoint: "mcp"}, &asked, nil, false, nil)
	u := f.State().Update
	if u == nil || len(u.Over) != 1 || u.Over[0] != (Write{From: "cs1", To: "cs2"}) {
		t.Fatalf("update in force: %+v, want only the write of cs2", u)
	}
}

// An apply planned before an update was recorded and ended after it wrote the
// folder on top of what the update read, and leaves the update in force.
func TestApplyRecordedAfterAnUpdateIsOnTopOfIt(t *testing.T) {
	var f Fold
	f.Changed("t1", "cs1", "cp1")
	asked := ""
	f.Updated(UpdateInForce{From: "read", To: "merged", TheirsCheckpoint: "tcp", MergedCheckpoint: "mcp"}, &asked, nil, false, nil)
	f.Applied("t1", "", "cs1", true, &Against{}) // planned before the update
	u := f.State().Update
	if u == nil || len(u.Over) != 1 || u.Over[0] != (Write{To: "cs1"}) || u.TheirsCheckpoint != "" {
		t.Fatalf("update in force: %+v, want the apply of cs1 on top", u)
	}
	// A later apply that was planned against the update resolves it.
	planned := f.State().Against()
	f.Applied("t1", "read", "merged", true, &planned)
	if f.State().Update != nil {
		t.Fatal("an apply planned against the update left it in force")
	}
}

// A fold that starts from a snapshot has no list of applies, but the folder
// holds what the latest one wrote: a turn that asked before the snapshot, with
// an apply before it, keeps that write on top of its update (#211).
func TestUpdateAfterARestoreKeepsTheLatestWrite(t *testing.T) {
	var before Fold
	before.Changed("t1", "cs1", "cp1")
	before.Applied("t1", "", "cs1", true, &Against{})
	var f Fold
	f.Restore(before.State().Snapshot())
	asked := "" // the turn asked before the apply
	f.Updated(UpdateInForce{From: "read", To: "merged", TheirsCheckpoint: "tcp", MergedCheckpoint: "mcp"}, &asked, nil, false, nil)
	u := f.State().Update
	if u == nil || len(u.Over) != 1 || u.Over[0] != (Write{To: "cs1"}) || u.TheirsCheckpoint != "" {
		t.Fatalf("update in force: %+v, want the latest apply's write on top", u)
	}
	// A turn that asked after the apply has nothing on top.
	var g Fold
	g.Restore(before.State().Snapshot())
	asked = "cp1"
	g.Updated(UpdateInForce{From: "read", To: "merged", TheirsCheckpoint: "tcp", MergedCheckpoint: "mcp"}, &asked, nil, false, nil)
	if u := g.State().Update; u == nil || len(u.Over) != 0 {
		t.Fatalf("update in force: %+v, want nothing on top", u)
	}
}

// FolderBaseline is the one rule for the checkpoint the folder holds: an
// update's theirs, else the latest apply's target, else the copy's base, and
// none while an update has applies' writes on top of it.
func TestFolderBaseline(t *testing.T) {
	var f Fold
	if cp, known := f.State().FolderBaseline(); cp != "" || !known {
		t.Fatalf("nothing applied: %q %v", cp, known)
	}
	f.Changed("t1", "cs1", "cp1")
	f.Applied("t1", "", "cs1", true, &Against{})
	if cp, known := f.State().FolderBaseline(); cp != "cp1" || !known {
		t.Fatalf("after an apply: %q %v", cp, known)
	}
	asked := "cp1"
	f.Updated(UpdateInForce{From: "read", To: "merged", TheirsCheckpoint: "tcp", MergedCheckpoint: "mcp"}, &asked, nil, false, nil)
	if cp, known := f.State().FolderBaseline(); cp != "tcp" || !known {
		t.Fatalf("after an update: %q %v", cp, known)
	}
	f.Changed("t2", "cs2", "cp2")
	f.Applied("t2", "", "cs2", true, &Against{}) // planned before the update was recorded
	if _, known := f.State().FolderBaseline(); known {
		t.Fatal("an update with an apply on top has a checkpoint")
	}
}
