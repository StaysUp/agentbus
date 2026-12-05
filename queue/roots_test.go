package queue

import (
	"encoding/json"
	"github.com/staysup/agentbus/ids"
	"slices"
	"testing"
	"time"
)

// A session's snapshot and changesets are roots until it closes; a snapshot
// job belongs to the session whose turn asked for it.
func TestBlobRoots(t *testing.T) {
	q, _ := open(t)
	const con, ref = "con_0123456789abcdef", "fld_0123456789abcdef"
	conn, err := q.RegisterRunner(DefaultTeam, "c", nil, HashToken(NewID("tok_")), &Capabilities{Wall: testWall(), Connector: con,
		Folders: []FolderInfo{{Ref: ref, Name: "p"}}})
	if err != nil {
		t.Fatal(err)
	}
	// The runner of the folder's machine runs the turn and takes the
	// snapshot, as a session made before 0.5 asked for one.
	r := conn
	// One session per folder turn, each with a snapshot and a changeset.
	session := func(cs, tree string) string {
		t.Helper()
		j, _, err := q.Create(DefaultTeam, KindTurn, "", Spec{Harness: "claude", FolderRef: ref, Machine: con, Isolate: true, Prompt: "p"}, Links{})
		if err != nil {
			t.Fatal(err)
		}
		_, a := take(t, q, r)
		if _, _, err := q.Start(r.ID, a.ID, 1, lease); err != nil {
			t.Fatal(err)
		}
		storedSnapshot(t, q, a.ID, SnapshotTaken{ID: tree, Times: tree + "-times", Git: tree + "-git"})
		if _, err := q.End(r.ID, a.ID, 1, Finish{Status: Finished, Session: j.Session, Result: mustResult(Result{Changeset: cs}),
			Workspace: &Workspace{Kind: WorkspaceCopy, Folder: "s"}}); err != nil {
			t.Fatal(err)
		}
		return j.Session
	}
	s1 := session("cs1", "tree1")
	session("cs2", "tree2")
	roots, err := q.BlobRoots()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		in   []string
		want []string
	}{{roots.Changesets, []string{"cs1", "cs2"}}, {roots.Trees, []string{"tree1", "tree1-git", "tree2", "tree2-git"}},
		{roots.Blobs, []string{"tree1-times", "tree2-times"}}} {
		for _, w := range c.want {
			if !slices.Contains(c.in, w) {
				t.Fatalf("%s not a root: %+v", w, roots)
			}
		}
	}
	if _, err := q.CloseSession(DefaultTeam, ids.WorkspaceID(s1)); err != nil {
		t.Fatal(err)
	}
	roots, _ = q.BlobRoots()
	for _, gone := range []string{"cs1", "tree1", "tree1-git", "tree1-times"} {
		if slices.Contains(roots.Changesets, gone) || slices.Contains(roots.Trees, gone) || slices.Contains(roots.Blobs, gone) {
			t.Fatalf("%s of a closed session is still a root: %+v", gone, roots)
		}
	}
	if !slices.Contains(roots.Changesets, "cs2") || !slices.Contains(roots.Trees, "tree2") || !slices.Contains(roots.Blobs, "tree2-times") {
		t.Fatalf("the open session's roots went: %+v", roots)
	}
}

// storedSnapshot stores a finished snapshot job that attempt asked for, as
// a store from before 0.5.1 holds one: the kind is retired, so nothing
// makes one now.
func storedSnapshot(t *testing.T, q *Queue, attempt string, taken SnapshotTaken) {
	t.Helper()
	j, _, err := q.create(DefaultTeam, "snapshot", "snapshot/"+attempt, Spec{}, Links{}, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := nanos(q.now())
	if _, err := q.db.Exec(`UPDATE jobs SET state = ?, result = ?, updated = ?, ended = ? WHERE id = ?`,
		Finished, string(mustResult(Result{Snapshot: &taken})), now, now, j.ID); err != nil {
		t.Fatal(err)
	}
}

func mustResult(r Result) []byte {
	b, err := json.Marshal(r)
	if err != nil {
		panic(err)
	}
	return b
}

// A finish control accepted and has not ended keeps its blobs: its result
// is the job's, so the changeset it names is a root, for the sweep and for
// the runner, however long control is stopped before it ends the job.
func TestAcceptedFinishKeepsItsBlobs(t *testing.T) {
	q, c := open(t)
	r := runner(t, q, 2)
	j := job(t, q, "")
	_, a := take(t, q, r)
	if _, _, err := q.Start(r.ID, a.ID, 1, lease); err != nil {
		t.Fatal(err)
	}
	f := Finish{Status: Finished, Session: j.Session, Result: mustResult(Result{Changeset: "cs_accepted"})}
	if _, _, err := q.Accept(r.ID, a.ID, 1, f); err != nil {
		t.Fatal(err)
	}
	c.add(24 * time.Hour) // control stopped a long time
	if _, err := q.Sweep(); err != nil {
		t.Fatal(err)
	}
	roots, err := q.BlobRoots()
	if err != nil || !slices.Contains(roots.Changesets, "cs_accepted") {
		t.Fatalf("blob roots %+v %v", roots.Changesets, err)
	}
	mine, err := q.RunnerBlobRoots(r.ID, 10*time.Minute)
	if err != nil || !slices.Contains(mine.Changesets, "cs_accepted") {
		t.Fatalf("the runner's roots %+v %v", mine.Changesets, err)
	}
	list, err := q.Accepted(Place{}, 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("accepted %+v %v", list, err)
	}
	if done, err := q.End(list[0].Runner, list[0].Attempt, list[0].Number, list[0].Finish); err != nil || done.State != Finished {
		t.Fatalf("end: %+v %v", done, err)
	}
	if roots, _ := q.BlobRoots(); !slices.Contains(roots.Changesets, "cs_accepted") {
		t.Fatalf("after the end: %+v", roots.Changesets)
	}
}

// In-turn updates on Result.Updates keep their From and To changesets in
// BlobRoots and RunnerBlobRoots until the session closes.
func TestBlobRootsKeepsInTurnUpdates(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 2)
	j := job(t, q, "")
	_, a := take(t, q, r)
	if _, _, err := q.Start(r.ID, a.ID, 1, lease); err != nil {
		t.Fatal(err)
	}
	res := Result{
		Changeset: "cs_turn",
		Updates: []UpdateResult{
			{From: "cs_from_1", To: "cs_to_1"},
			{From: "cs_from_2", To: "cs_to_2"},
		},
	}
	if _, err := q.End(r.ID, a.ID, 1, Finish{Status: Finished, Session: j.Session, Result: mustResult(res),
		Workspace: &Workspace{Kind: WorkspaceCopy, Folder: "s"}}); err != nil {
		t.Fatal(err)
	}
	roots, err := q.BlobRoots()
	if err != nil {
		t.Fatal(err)
	}
	mine, err := q.RunnerBlobRoots(r.ID, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for _, cs := range []string{"cs_turn", "cs_from_1", "cs_to_1", "cs_from_2", "cs_to_2"} {
		if !slices.Contains(roots.Changesets, cs) {
			t.Fatalf("%s missing from BlobRoots: %+v", cs, roots.Changesets)
		}
		if !slices.Contains(mine.Changesets, cs) {
			t.Fatalf("%s missing from RunnerBlobRoots: %+v", cs, mine.Changesets)
		}
	}
	if _, err := q.CloseSession(DefaultTeam, ids.WorkspaceID(j.Session)); err != nil {
		t.Fatal(err)
	}
	roots, err = q.BlobRoots()
	if err != nil {
		t.Fatal(err)
	}
	for _, cs := range []string{"cs_turn", "cs_from_1", "cs_to_1", "cs_from_2", "cs_to_2"} {
		if slices.Contains(roots.Changesets, cs) {
			t.Fatalf("%s still in BlobRoots after close: %+v", cs, roots.Changesets)
		}
	}
}

func TestBackfillTurnUpdates(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 2)
	j := job(t, q, "")
	_, a := take(t, q, r)
	if _, _, err := q.Start(r.ID, a.ID, 1, lease); err != nil {
		t.Fatal(err)
	}
	// Simulate pre-0.6.12 ended turn job where res.Updates was cleared.
	if _, err := q.End(r.ID, a.ID, 1, Finish{Status: Finished, Session: j.Session,
		Result:    mustResult(Result{Changeset: "cs_turn", ChangesEvent: "evt_tc_1"}),
		Workspace: &Workspace{Kind: WorkspaceCopy, Folder: "s"}}); err != nil {
		t.Fatal(err)
	}
	n, err := q.BackfillTurnUpdates(map[string][]UpdateResult{
		j.Turn: {{From: "cs_from", To: "cs_to"}},
	})
	if err != nil || n != 1 {
		t.Fatalf("BackfillTurnUpdates = (%d, %v), want (1, nil)", n, err)
	}
	// Idempotent: second run skips the already-backfilled job.
	if n, err := q.BackfillTurnUpdates(map[string][]UpdateResult{
		j.Turn: {{From: "cs_other_from", To: "cs_other_to"}},
	}); err != nil || n != 0 {
		t.Fatalf("second BackfillTurnUpdates = (%d, %v), want (0, nil)", n, err)
	}
	roots, err := q.BlobRoots()
	if err != nil {
		t.Fatal(err)
	}
	mine, err := q.RunnerBlobRoots(r.ID, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for _, cs := range []string{"cs_turn", "cs_from", "cs_to"} {
		if !slices.Contains(roots.Changesets, cs) {
			t.Fatalf("%s missing from BlobRoots: %+v", cs, roots.Changesets)
		}
		if !slices.Contains(mine.Changesets, cs) {
			t.Fatalf("%s missing from RunnerBlobRoots: %+v", cs, mine.Changesets)
		}
	}
}
