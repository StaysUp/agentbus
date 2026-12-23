package store

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
)

// Both failures leave work only in the copy. This reads the actual record
// shapes, including after control closes and reopens its database.
func TestUnrecordedCopySurvivesRecordRestart(t *testing.T) {
	for name, changes := range map[string]*event.TurnChanges{
		"unreadable checkpoint": {Error: "the workspace could not be read at the end"},
		"refused upload":        {Isolated: true, From: "cp1", To: "cp2", Count: 1},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "events.db")
			s := open(t, path)
			for _, e := range []event.Event{
				{ID: "s1", Kind: event.TurnStarted, Workspace: "ws1", Session: "s1", Turn: "t1"},
				{ID: "c1", Kind: event.TurnChanged, Session: "s1", Turn: "t1", Changeset: "cs1", Checkpoint: "cp1"},
				{ID: "s2", Kind: event.TurnStarted, Workspace: "ws1", Session: "s1", Turn: "t2"},
				{ID: "c2", Kind: event.TurnChanged, Session: "s1", Turn: "t2", Changes: changes},
				{ID: "a1", Kind: event.WorkspaceApplied, Workspace: "ws1", Turn: "t1",
					Applied: &event.Applied{Result: "applied", To: "cs1", Turns: []string{"t1"}}},
			} {
				e.Time = time.Now().UTC()
				mustAppend(t, s, e)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s = open(t, path)
			check := func() {
				t.Helper()
				st, err := s.Applied("ws1")
				if err != nil || st.Settled() || !reflect.DeepEqual(st.Unrecorded, []string{"t2"}) ||
					st.Head() != "t1" || st.Mark != 0 {
					t.Fatalf("copy after restart: %+v, %v", st, err)
				}
			}
			check()
			// A failed reset cannot claim that the copy was discarded.
			mustAppend(t, s, event.Event{ID: "failed", Kind: event.WorkspaceFailed, Workspace: "ws1",
				Failed: &event.Failed{Action: "discard", Error: "the copy could not be reset"}, Time: time.Now().UTC()})
			check()
			mustAppend(t, s, event.Event{ID: "discarded", Kind: event.WorkspaceDiscarded, Workspace: "ws1",
				Discarded: &event.Discarded{ResetTo: "cp1", DroppedTurns: []string{"t2"}}, Time: time.Now().UTC()})
			if st, err := s.Applied("ws1"); err != nil || !st.Settled() || len(st.Unrecorded) != 0 {
				t.Fatalf("successful reset: %+v, %v", st, err)
			}
		})
	}
}

func TestBareAndDirectChangesDoNotPinACopy(t *testing.T) {
	for name, changes := range map[string]*event.TurnChanges{
		"no change list": nil,
		"direct":         {Count: 1, Files: []event.ChangedFile{{Path: "direct.txt", Change: "added"}}},
		"empty":          {},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			mustAppend(t, s, event.Event{ID: "s", Kind: event.TurnStarted, Workspace: "ws1", Session: "s1", Turn: "t1", Time: t0})
			mustAppend(t, s, event.Event{ID: "c", Kind: event.TurnChanged, Session: "s1", Turn: "t1", Changes: changes, Time: t0})
			if st, err := s.Applied("ws1"); err != nil || !st.Settled() || len(st.Unrecorded) != 0 {
				t.Fatalf("non-copy change: %+v, %v", st, err)
			}
		})
	}
}

// A lost runner emits run.ended but no turn.changed. The started copy turn
// must remain unresolved when an earlier saved turn is applied.
func TestInterruptedCopySurvivesRecordRestart(t *testing.T) {
	for _, resolve := range []string{"changeset", "discard"} {
		t.Run(resolve, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "events.db")
			s := open(t, path)
			copy := true
			for _, e := range []event.Event{
				{ID: "s1", Kind: event.TurnStarted, Workspace: "ws1", Session: "s1", Turn: "t1"},
				{ID: "c1", Kind: event.TurnChanged, Session: "s1", Turn: "t1", Changeset: "cs1", Checkpoint: "cp1"},
				// A migrated workspace can be recorded after its first turns.
				{ID: "ws", Kind: event.WorkspaceCreated, Workspace: "ws1", Sandbox: &copy, FolderRef: "fld_0123456789abcdef"},
				{ID: "s2", Kind: event.TurnStarted, Workspace: "ws1", Session: "s1", Turn: "t2"},
				{ID: "lost", Kind: event.RunEnded, Session: "s1", Turn: "t2", Unsettled: true, State: RunFailed},
				{ID: "a1", Kind: event.WorkspaceApplied, Workspace: "ws1", Turn: "t1",
					Applied: &event.Applied{Result: "applied", To: "cs1", Turns: []string{"t1"}}},
			} {
				e.Time = t0
				mustAppend(t, s, e)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s = open(t, path)
			if st, err := s.Applied("ws1"); err != nil || st.Settled() ||
				!reflect.DeepEqual(st.Unrecorded, []string{"t2"}) {
				t.Fatalf("lost copy after restart: %+v, %v", st, err)
			}
			if resolve == "discard" {
				mustAppend(t, s, event.Event{ID: "d", Kind: event.WorkspaceDiscarded, Workspace: "ws1",
					Discarded: &event.Discarded{ResetTo: "cp1", DroppedTurns: []string{"t2"}}, Time: t0})
			} else {
				mustAppend(t, s, event.Event{ID: "s3", Kind: event.TurnStarted, Workspace: "ws1", Session: "s1", Turn: "t3", Time: t0})
				mustAppend(t, s, event.Event{ID: "c3", Kind: event.TurnChanged, Session: "s1", Turn: "t3",
					Changeset: "cs3", Checkpoint: "cp3", Time: t0})
				mustAppend(t, s, event.Event{ID: "a3", Kind: event.WorkspaceApplied, Workspace: "ws1", Turn: "t3",
					Applied: &event.Applied{Result: "applied", To: "cs3", Turns: []string{"t1", "t3"}}, Time: t0})
			}
			if st, err := s.Applied("ws1"); err != nil || !st.Settled() || len(st.Unrecorded) != 0 {
				t.Fatalf("resolved copy: %+v, %v", st, err)
			}
		})
	}
}
