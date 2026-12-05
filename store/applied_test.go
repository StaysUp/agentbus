package store

import (
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
)

// TestAppliedChangesNotKept: a turn.changed with ChangesNotKept leaves the
// copy unsettled through later applies until a later turn records a changeset,
// or the copy is discarded or closed; late/backfilled turn.ended events do not
// alter Unkept.
func TestAppliedChangesNotKept(t *testing.T) {
	s := newStore(t)
	now := time.Now().UTC()
	const ws = ids.WorkspaceID("ws_1234567890abcdef")

	mustAppend(t, s, event.Event{ID: "ts-1", Kind: event.TurnStarted, Time: now, Session: "s1", Turn: "t1", Workspace: string(ws)})
	mustAppend(t, s, event.Event{ID: "tc-1", Kind: event.TurnChanged, Time: now, Session: "s1", Turn: "t1", Changeset: "cs1", Checkpoint: "cp1"})

	mustAppend(t, s, event.Event{ID: "ts-2", Kind: event.TurnStarted, Time: now, Session: "s1", Turn: "t2", Workspace: string(ws)})
	mustAppend(t, s, event.Event{ID: "tc-2", Kind: event.TurnChanged, Time: now, Session: "s1", Turn: "t2", Checkpoint: "cp1", ChangesNotKept: true})

	// Applying t1 moves the folder to t1, but t2's unrecorded work stays in the copy.
	mustAppend(t, s, event.Event{ID: "ta-1", Kind: event.WorkspaceApplied, Time: now, Workspace: string(ws), Session: "s1", Turn: "t1",
		Applied: &event.Applied{Turns: []string{"t1"}, To: "cs1", Result: "applied"}})

	st, err := s.Applied(ws)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Unkept || st.Settled() {
		t.Fatalf("after t1 applied with t2 changes_not_kept: Unkept=%v Settled()=%v, want true/false", st.Unkept, st.Settled())
	}

	// Discarding settles the copy again, and a late turn.ended for t2 cannot
	// flip Unkept back on.
	mustAppend(t, s, event.Event{ID: "wd-1", Kind: event.WorkspaceDiscarded, Time: now, Workspace: string(ws), Session: "s1",
		Discarded: &event.Discarded{ResetTo: "cp1"}})
	mustAppend(t, s, event.Event{ID: "te-2-late", Kind: event.TurnEnded, Time: now, Turn: "t2", State: "failed", Error: "changes_not_kept"})
	st, err = s.Applied(ws)
	if err != nil {
		t.Fatal(err)
	}
	if st.Unkept || !st.Settled() {
		t.Fatalf("after discard + late turn.ended: Unkept=%v Settled()=%v, want false/true", st.Unkept, st.Settled())
	}

	// Another changes_not_kept turn (with file diffs but no changeset) makes
	// the copy unsettled again until t4 records a changeset and is applied.
	mustAppend(t, s, event.Event{ID: "ts-3", Kind: event.TurnStarted, Time: now, Session: "s1", Turn: "t3", Workspace: string(ws)})
	mustAppend(t, s, event.Event{ID: "tc-3", Kind: event.TurnChanged, Time: now, Session: "s1", Turn: "t3",
		Changes: &event.TurnChanges{Isolated: true, From: "cp1", To: "t3"}, Checkpoint: "t3", ChangesNotKept: true})
	if st, err = s.Applied(ws); err != nil || !st.Unkept || st.Settled() {
		t.Fatalf("after second changes_not_kept: Unkept=%v settled=%v err=%v", st.Unkept, st.Settled(), err)
	}
	mustAppend(t, s, event.Event{ID: "ts-4", Kind: event.TurnStarted, Time: now, Session: "s1", Turn: "t4", Workspace: string(ws)})
	mustAppend(t, s, event.Event{ID: "tc-4", Kind: event.TurnChanged, Time: now, Session: "s1", Turn: "t4", Changeset: "cs4", Checkpoint: "cp4"})
	// Late turn.ended for t3 after t4 resolved Unkept must not poison state.
	mustAppend(t, s, event.Event{ID: "te-3-late", Kind: event.TurnEnded, Time: now, Turn: "t3", State: "failed", Error: "changes_not_kept"})
	if st, err = s.Applied(ws); err != nil || st.Unkept || st.Settled() {
		t.Fatalf("after t4 unapplied changeset + late turn.ended: Unkept=%v settled=%v err=%v", st.Unkept, st.Settled(), err)
	}
	mustAppend(t, s, event.Event{ID: "ta-4", Kind: event.WorkspaceApplied, Time: now, Workspace: string(ws), Session: "s1", Turn: "t4",
		Applied: &event.Applied{Turns: []string{"t4"}, To: "cs4", Result: "applied"}})
	if st, err = s.Applied(ws); err != nil || st.Unkept || !st.Settled() {
		t.Fatalf("after applying t4: Unkept=%v settled=%v err=%v", st.Unkept, st.Settled(), err)
	}
}
