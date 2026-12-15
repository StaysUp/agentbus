package queue

import (
	"errors"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
)

func discardPreviewRig(t *testing.T) (*Queue, Runner, ids.WorkspaceID, *PreviewCursor) {
	t.Helper()
	q, _ := open(t)
	r := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Connector: conA})
	first := makeJob(t, q, Spec{Harness: "claude", FolderRef: refX, Machine: conA, Isolate: true})
	runJob(t, q, r, Result{Changeset: hexOf('1'), Checkpoint: "cp1"})
	ws := ids.WorkspaceID(first.Session)
	_, cursor, err := q.Preview(DefaultTeam, ws)
	if err != nil {
		t.Fatal(err)
	}
	runKind(t, q, r, Result{Preview: &PreviewResult{}}, true)
	return q, r, ws, &cursor
}

func refusedDiscardPreview(t *testing.T, q *Queue, ws ids.WorkspaceID, preview *PreviewCursor) {
	t.Helper()
	if _, created, err := q.DiscardPreview(DefaultTeam, ws, conA, nil, preview); created || !errors.Is(err, ErrDiscardPreview) {
		t.Fatalf("discard against an unavailable preview: created %v, err %v, want no job and ErrDiscardPreview", created, err)
	}
}

func TestDiscardPreviewRefusesEarlierWorkEvenWithoutKeptChanges(t *testing.T) {
	q, r, ws, preview := discardPreviewRig(t)
	// Different session, same workspace. Queued, taken and running work must
	// all stop a preview-bound discard, even before any change is recorded.
	later := wsTurn(t, q, string(ws), "s_other", "", false)
	refusedDiscardPreview(t, q, ws, preview)
	j, attempt := take(t, q, r)
	if j.ID != later.ID {
		t.Fatalf("took %s, want the later turn %s", j.ID, later.ID)
	}
	refusedDiscardPreview(t, q, ws, preview)
	if _, _, err := q.Start(r.ID, attempt.ID, attempt.Number, lease); err != nil {
		t.Fatal(err)
	}
	refusedDiscardPreview(t, q, ws, preview)
	if _, err := q.End(r.ID, attempt.ID, attempt.Number, Finish{Status: Failed}); err != nil {
		t.Fatal(err)
	}
	if head, actions, _, err := q.AppliableCursor(DefaultTeam, ws); err != nil || head != preview.Turn || actions != preview.Applies {
		t.Fatalf("test needs the same apply cursor: %q, %d, %v", head, actions, err)
	}
	refusedDiscardPreview(t, q, ws, preview)
}

func TestDiscardPreviewWaitsForDeferredCommandsButNotDeferredCleanup(t *testing.T) {
	for _, kind := range []string{KindExec, KindPutAway} {
		t.Run(kind, func(t *testing.T) {
			q, r, ws, preview := discardPreviewRig(t)
			later := q.now().Add(time.Minute)
			_, _, err := q.createAt(DefaultTeam, kind, "", Spec{Workspace: ws, Machine: conA}, Links{}, nil, "", nil, &later, nil)
			if err != nil {
				t.Fatal(err)
			}
			if kind == KindExec {
				refusedDiscardPreview(t, q, ws, preview)
				return
			}
			discard, created, err := q.DiscardPreview(DefaultTeam, ws, conA, nil, preview)
			if err != nil || !created {
				t.Fatalf("discard with deferred cleanup: created %v, err %v", created, err)
			}
			if j, _ := take(t, q, r); j.ID != discard.ID {
				t.Fatalf("took %s, want guarded discard %s", j.ID, discard.ID)
			}
		})
	}
}

func TestDiscardPreviewOrdersConcurrentWork(t *testing.T) {
	for range 8 {
		q, r, ws, preview := discardPreviewRig(t)
		other := wsTurn(t, q, "ws_unrelated", "s_unrelated", "", false)
		if j := runJob(t, q, r, Result{}); j.ID != other.ID {
			t.Fatalf("finished %s, want unrelated work %s", j.ID, other.ID)
		}
		type result struct {
			job Job
			err error
		}
		added := make(chan result, 1)
		go func() {
			j, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", Workspace: ws, Session: ids.SessionID(ws)}, Links{})
			added <- result{j, err}
		}()
		discard, created, err := q.DiscardPreview(DefaultTeam, ws, conA, nil, preview)
		work := <-added
		if work.err != nil {
			t.Fatal(work.err)
		}
		first, _ := take(t, q, r)
		switch {
		case created && err == nil && first.ID == discard.ID:
			// The accepted reset is a barrier in front of newer work.
		case !created && errors.Is(err, ErrDiscardPreview) && first.ID == work.job.ID:
			// The newer work arrived first. It has no discard behind it.
		default:
			t.Fatalf("discard created %v err %v, first job %s, work %s, discard %s", created, err, first.ID, work.job.ID, discard.ID)
		}
	}
}

// A command can finish after the last checkpoint, or even while another
// turn takes one. Only a turn started after the command covers all its edits.
func TestDiscardPreviewNeedsCheckpointAfterCommand(t *testing.T) {
	r := newPutAwayRig(t, Result{Changeset: hexOf('1'), Checkpoint: "cp1"})
	preview := func() *PreviewCursor {
		t.Helper()
		r.record(t)
		_, cursor, err := r.q.Preview(DefaultTeam, r.ws)
		if err != nil {
			t.Fatal(err)
		}
		runKind(t, r.q, r.rn, Result{Preview: &PreviewResult{}}, true)
		return &cursor
	}
	first := preview()
	commandIn(t, r.q, r.ws, string(r.ws), first.Turn, "make test")
	_, cmd := startTaken(t, r.q, r.rn)
	r.c.add(time.Second)
	makeJob(t, r.q, Spec{Session: ids.SessionID(r.ws)})
	_, overlapping := startTaken(t, r.q, r.rn)
	// The clock steps back. Timestamps now put the command's end before
	// the turn's start despite the overlap.
	r.c.add(-time.Second)
	if _, err := r.q.End(r.rn.ID, cmd.ID, cmd.Number, Finish{Status: Finished}); err != nil {
		t.Fatal(err)
	}
	r.c.add(time.Second)
	// Retrying Start after the command ended must keep the first start.
	if _, _, err := r.q.Start(r.rn.ID, overlapping.ID, overlapping.Number, lease); err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.End(r.rn.ID, overlapping.ID, overlapping.Number, Finish{Status: Finished,
		Result: mustResult(Result{Changeset: hexOf('2'), Checkpoint: "cp2"})}); err != nil {
		t.Fatal(err)
	}
	refusedDiscardPreview(t, r.q, r.ws, preview())

	makeJob(t, r.q, Spec{Session: ids.SessionID(r.ws)})
	runJob(t, r.q, r.rn, Result{Changeset: hexOf('3'), Checkpoint: "cp3"})
	if _, created, err := r.q.DiscardPreview(DefaultTeam, r.ws, conA, nil, preview()); err != nil || !created {
		t.Fatalf("discard after a covering turn: created %v, err %v", created, err)
	}
}

func TestDiscardPreviewCannotResetUnrecordedTurn(t *testing.T) {
	r := newPutAwayRig(t, Result{Changeset: hexOf('1'), Checkpoint: "cp1"})
	for _, e := range []event.Event{
		{ID: "start_t2", Kind: event.TurnStarted, Session: string(r.ws), Workspace: string(r.ws), Turn: "t2"},
		{ID: "changed_t2", Kind: event.TurnChanged, Session: string(r.ws), Turn: "t2",
			Changes: &event.TurnChanges{Error: "the workspace could not be read at the end"}},
	} {
		e.Time = r.c.now()
		if _, _, err := r.st.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	_, cursor, err := r.q.Preview(DefaultTeam, r.ws)
	if err != nil {
		t.Fatal(err)
	}
	runKind(t, r.q, r.rn, Result{Preview: &PreviewResult{}}, true)
	if status, err := r.q.CheckPreview(DefaultTeam, r.ws, cursor); err != nil || status.Stale || status.CanDiscard {
		t.Fatalf("want a readable preview without Discard: %+v, %v", status, err)
	}
	refusedDiscardPreview(t, r.q, r.ws, &cursor)
	if _, created, err := r.q.Discard(DefaultTeam, r.ws, conA, nil); err != nil || !created {
		t.Fatalf("workspace-wide discard: created %v, err %v", created, err)
	}
}
