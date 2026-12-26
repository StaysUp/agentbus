package jobs

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// A turn's changes reach the record only when the finisher ends its job
// (turn.changed, then End). Between the runner's finish and that end, with
// the finisher held, the workspace's changes are not ready: the preview and
// an apply of the whole workspace answer ErrTurnNotEnded, never nothing (no
// copy yet, or all applied), which made the cockpit's "N files changed, not
// applied" line miss turns (#457). Once the finisher ends the job they read
// the turn's changes. Both turns are checked: the first, before the
// workspace has its copy, and a later one, after everything was applied.
func TestChangesNotReadyUntilTheFinisherEnds(t *testing.T) {
	const machine, folder = "con_aaaaaaaaaaaaaaaa", "fld_0123456789abcdef"
	q, err := openQueue(filepath.Join(t.TempDir(), "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close(); st.Close() })
	q.ReadAppliedWith(st.Applied)
	r, err := q.RegisterRunner(queue.DefaultTeam, "r", nil, "hash",
		&queue.Capabilities{Machine: machine, Wall: &queue.WallReport{Engine: "srt", Levels: []string{queue.WallCopy}, InPlace: true}})
	if err != nil {
		t.Fatal(err)
	}
	// finished takes the next job of lane, starts it and has the runner send
	// its finish, which control accepts. The finisher does not run: the
	// returned finish is what it would end.
	finished := func(lane queue.Lane, res queue.Result, ws *queue.Workspace) queue.AcceptedFinish {
		t.Helper()
		j, a, ok, _, err := q.Take(r.ID, time.Minute, lane)
		if err != nil || !ok {
			t.Fatalf("take: %v %v", ok, err)
		}
		if _, _, err := q.Start(r.ID, a.ID, a.Number, time.Minute); err != nil {
			t.Fatal(err)
		}
		if j.Kind == queue.KindTurn {
			// The runner records a turn's start before its agent starts.
			if _, err := st.AppendOnce(event.Event{ID: "evt_ts_" + j.Turn, Kind: event.TurnStarted, Session: j.Session, Turn: j.Turn}); err != nil {
				t.Fatal(err)
			}
		}
		b, _ := json.Marshal(res)
		f := queue.Finish{Status: queue.Finished, Result: b}
		if ws != nil {
			f.Session, f.Workspace = j.Session, ws
		}
		if _, _, err := q.Accept(r.ID, a.ID, a.Number, f); err != nil {
			t.Fatal(err)
		}
		return queue.AcceptedFinish{Runner: r.ID, Attempt: a.ID, Number: a.Number, Job: j, Finish: f}
	}
	end := func(a queue.AcceptedFinish) {
		t.Helper()
		if j, err := endAccepted(st, q, a); err != nil || j.Ended == nil {
			t.Fatalf("end %s: %v", a.Job.ID, err)
		}
	}
	notReady := func(when string, ws ids.WorkspaceID) {
		t.Helper()
		if _, _, _, err := q.PreviewBy(queue.DefaultTeam, ws, nil); !errors.Is(err, queue.ErrTurnNotEnded) {
			t.Fatalf("preview %s: %v, want ErrTurnNotEnded", when, err)
		}
		if _, _, err := q.ApplyWorkspace(queue.DefaultTeam, ws, "", nil); !errors.Is(err, queue.ErrTurnNotEnded) {
			t.Fatalf("apply %s: %v, want ErrTurnNotEnded", when, err)
		}
	}
	previewOf := func(when string, ws ids.WorkspaceID, want string) {
		t.Helper()
		p, turn, _, err := q.PreviewBy(queue.DefaultTeam, ws, nil)
		if err != nil || turn != want {
			t.Fatalf("preview %s: turn %q, %v; want a preview up to %s", when, turn, err, want)
		}
		// Nobody runs it: stopped, as the API stops a preview it gave up on.
		if _, err := q.Cancel(queue.DefaultTeam, p.ID); err != nil {
			t.Fatal(err)
		}
	}

	// The first turn, in a copy of the folder.
	first, _, err := q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Prompt: "x",
		FolderRef: folder, Machine: machine, Isolate: true}, queue.Links{})
	if err != nil {
		t.Fatal(err)
	}
	ws := ids.WorkspaceID(first.Session)
	t1 := finished(queue.LaneInteractive, queue.Result{Changeset: "blob1", Checkpoint: "cp1", Changes: turnChanges("cp1")},
		&queue.Workspace{Kind: queue.WorkspaceCopy, Space: first.ID})
	notReady("while the first turn's finish waits", ws)
	end(t1)
	previewOf("once the first turn ended", ws, first.Turn)

	// Apply it, so nothing in the record is left unapplied.
	if _, _, err := q.ApplyWorkspace(queue.DefaultTeam, ws, "", nil); err != nil {
		t.Fatal(err)
	}
	end(finished(queue.LaneFolders, queue.Result{Apply: &queue.ApplyResult{Files: []string{"a.txt"}}}, nil))
	if _, _, _, err := q.PreviewBy(queue.DefaultTeam, ws, nil); !errors.Is(err, queue.ErrAllApplied) {
		t.Fatalf("preview with everything applied and no turn running: %v, want ErrAllApplied", err)
	}

	// A later turn of the same session.
	second, _, err := q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Session: ids.SessionID(first.Session), Prompt: "y"}, queue.Links{})
	if err != nil {
		t.Fatal(err)
	}
	t2 := finished(queue.LaneInteractive, queue.Result{Changeset: "blob2", Checkpoint: "cp2", Changes: turnChanges("cp2")}, nil)
	notReady("while a later turn's finish waits", ws)
	end(t2)
	previewOf("once the later turn ended", ws, second.Turn)
}
