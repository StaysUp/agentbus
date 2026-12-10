package queue

import (
	"errors"
	"testing"
	"time"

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
