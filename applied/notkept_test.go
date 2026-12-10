package applied

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

// Ahmed El Nashar's #262 cases: applying t1 must not settle work from t2
// that exists only in the copy, and Discard must reset that work.
func TestUnrecordedWorkNeedsTheCopy(t *testing.T) {
	var f Fold
	f.Changed("t1", "cs1", "cp1")
	f.NotKept("t2")
	f.NotKept("t2")
	f.Applied("t1", "cs1", true, nil)
	check := func(f *Fold) {
		t.Helper()
		s := f.State()
		if s.Settled() || !reflect.DeepEqual(s.Unrecorded, []string{"t2"}) ||
			s.Head() != "t1" || s.Mark != 0 || s.Changed("t2") {
			t.Fatalf("unrecorded work was treated as applied or appliable: %+v", s)
		}
	}
	check(&f)
	// A snapshot, including one persisted as JSON, keeps the same obligation.
	raw, err := json.Marshal(f.State().Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	var sn AppliedSnapshot
	if err := json.Unmarshal(raw, &sn); err != nil {
		t.Fatal(err)
	}
	var restored Fold
	restored.Restore(sn)
	check(&restored)
	// Re-reading an earlier successful outcome, or a failed apply, cannot
	// erase a newer unrecorded result.
	restored.Changed("t1", "cs1", "cp1")
	restored.Applied("t1", "cs1", false, nil)
	check(&restored)

	// A new complete changeset includes t2's work, but now t3 must be applied.
	restored.Changed("t3", "cs3", "cp3")
	if s := restored.State(); len(s.Unrecorded) != 0 || s.Settled() || s.Head() != "t3" {
		t.Fatalf("later recorded work: %+v", s)
	}
	restored.Applied("t3", "cs3", true, nil)
	if !restored.State().Settled() {
		t.Fatal("recorded and applied work kept the copy forever")
	}

	// Discard and explicit Close resolve work actually removed from the copy.
	f.Discarded(time.Unix(1, 0), []string{"t2"})
	if s := f.State(); !s.Settled() || len(s.Unrecorded) != 0 {
		t.Fatalf("successful discard left unrecorded work: %+v", s)
	}
	f.NotKept("t4")
	f.Closed(time.Unix(2, 0))
	if s := f.State(); !s.Settled() || len(s.Unrecorded) != 0 {
		t.Fatalf("closed copy retained its old work: %+v", s)
	}
}

func TestOldSnapshotHasNoUnrecordedWork(t *testing.T) {
	var f Fold
	f.NotKept("old-inline-turn")
	var sn AppliedSnapshot
	if err := json.Unmarshal([]byte(`{"turns":[{"turn":"t1","changeset":"cs1","checkpoint":"cp1"}],"mark":0,"applied":true,"applied_turn":"t1","applied_to":"cs1"}`), &sn); err != nil {
		t.Fatal(err)
	}
	f.Restore(sn)
	if s := f.State(); !s.Settled() || len(s.Unrecorded) != 0 {
		t.Fatalf("old snapshot did not replace the preceding record: %+v", s)
	}
}
