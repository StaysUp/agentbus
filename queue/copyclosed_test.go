package queue

import (
	"testing"

	"github.com/staysup/agentbus/ids"
)

// A job's workspace says whether its copy was closed since it was last used
// (#197). While it was not, the runner must find the copy and never makes one
// in its place; after a finished close it makes a fresh one, which the next
// turn's changes then describe. A put-away that kept the copy changed nothing.
func TestWorkspaceSaysWhenItsCopyWasClosed(t *testing.T) {
	q, _ := open(t)
	rn := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Machine: conA})
	first := makeJob(t, q, Spec{Harness: "claude", FolderRef: refX, Machine: conA, Isolate: true})
	runJob(t, q, rn, Result{Changeset: hexOf('1'), Checkpoint: "cp1"})
	ws := ids.WorkspaceID(first.Session)
	head := func(wantClosed bool, wantFrom string) {
		t.Helper()
		w, err := workspaceOf(q.db, first)
		if err != nil || w == nil {
			t.Fatalf("workspaceOf: %+v %v", w, err)
		}
		if w.CopyClosed != wantClosed || w.DiffFrom != wantFrom {
			t.Fatalf("CopyClosed %v, DiffFrom %q; want %v, %q", w.CopyClosed, w.DiffFrom, wantClosed, wantFrom)
		}
	}
	head(false, "cp1")

	closeAndFinish(t, q, rn, ws)
	head(true, "")

	// The next turn makes a fresh copy and records its changes: from then on
	// that copy must be found.
	makeJob(t, q, Spec{Harness: "claude", Session: ids.SessionID(first.Session)})
	runJob(t, q, rn, Result{Changeset: hexOf('2'), Checkpoint: "cp2"})
	head(false, "cp2")

	// A put-away that kept the copy did not remove it.
	pa, _, err := q.create(DefaultTeam, KindPutAway, "", Spec{Workspace: ws}, Links{}, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.db.Exec(`UPDATE jobs SET state = ?, ended = ?, result = ? WHERE id = ?`,
		Finished, nanos(q.now().Add(1)), `{"kept":"`+KeptUsed+`"}`, pa.ID); err != nil {
		t.Fatal(err)
	}
	head(false, "cp2")

	// A put-away that went removed the copy, as a close does.
	gone, _, err := q.create(DefaultTeam, KindPutAway, "", Spec{Workspace: ws}, Links{}, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.db.Exec(`UPDATE jobs SET state = ?, ended = ?, result = ? WHERE id = ?`,
		Finished, nanos(q.now().Add(2)), `{}`, gone.ID); err != nil {
		t.Fatal(err)
	}
	head(true, "")
}
