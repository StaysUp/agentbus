package queue

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/workspace"
)

// copyTurn is a running turn in workspace ws's copy of folder ref, or on the
// folder itself when isolate is false.
func copyTurn(t *testing.T, q *Queue, r Runner, ws, ref string, isolate bool) Job {
	j, _ := copyTurnAt(t, q, r, ws, ref, isolate)
	return j
}

// copyTurnAt is copyTurn, with its attempt.
func copyTurnAt(t *testing.T, q *Queue, r Runner, ws, ref string, isolate bool) (Job, Attempt) {
	t.Helper()
	j, _, err := q.Create(DefaultTeam, KindTurn, "k-"+ws, Spec{Harness: "claude", FolderRef: ref,
		Isolate: isolate, Workspace: ids.WorkspaceID(ws), Prompt: "hi"}, Links{})
	if err != nil {
		t.Fatal(err)
	}
	_, a := take(t, q, r)
	if _, _, err := q.Start(r.ID, a.ID, a.Number, lease); err != nil {
		t.Fatal(err)
	}
	return j, a
}

// The agent's asks are counted and heard on its attempt's answers, with the
// merge base read when the first was made. A turn not running, or one on
// the person's own folder, has nothing to update.
func TestAskUpdateIsHeard(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 4)
	queued := job(t, q, "k0")
	if err := q.AskUpdate(DefaultTeam, queued.Turn); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a queued turn: %v, want ErrNotFound", err)
	}
	_, a := take(t, q, r)
	if _, _, err := q.Start(r.ID, a.ID, a.Number, lease); err != nil {
		t.Fatal(err)
	}
	if err := q.AskUpdate(DefaultTeam, queued.Turn); !errors.Is(err, ErrNoCopy) {
		t.Fatalf("a turn on the person's folder: %v, want ErrNoCopy", err)
	}
	j, at := copyTurnAt(t, q, r, "w1", "fld_1", true)
	if u, err := q.AttemptUpdate(r.ID, at.ID, at.Number); err != nil || u != nil {
		t.Fatalf("before an ask: %+v, %v", u, err)
	}
	for i := 1; i <= 2; i++ {
		if err := q.AskUpdate(DefaultTeam, j.Turn); err != nil {
			t.Fatal(err)
		}
		if u, err := q.AttemptUpdate(r.ID, at.ID, at.Number); err != nil || u == nil || u.Asks != i || u.Base != "" {
			t.Fatalf("after ask %d: %+v, %v", i, u, err)
		}
	}
}

// An apply tells the turns running in other workspaces' copies of the same
// folder, and only those, with a note naming the files.
func TestFolderMovedNotesOtherCopies(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 8)
	applied := copyTurn(t, q, r, "w1", "fld_1", true)
	other := copyTurn(t, q, r, "w2", "fld_1", true)
	elsewhere := copyTurn(t, q, r, "w3", "fld_2", true)
	direct := copyTurn(t, q, r, "w4", "fld_1", false)
	apply := Job{Team: DefaultTeam, Kind: KindApply, Spec: Spec{Workspace: "w1"}}
	if err := q.FolderMoved(apply, []string{"a.go", "b.go", "c.go", "d.go"}, 4); err != nil {
		t.Fatal(err)
	}
	want := "Your folder changed: 4 files (a.go, b.go, c.go, ...). Call update_files when you are ready, to take the changes into your files."
	if got, _ := q.PendingNotes(DefaultTeam, other.Session); len(got) != 1 || got[0].Text != want {
		t.Fatalf("the other copy's turn got %+v, want %q", got, want)
	}
	for _, j := range []Job{applied, elsewhere, direct} {
		if got, _ := q.PendingNotes(DefaultTeam, j.Session); len(got) != 0 {
			t.Errorf("turn %s of workspace %s got %+v", j.Turn, j.Spec.Workspace, got)
		}
	}
	if got := folderMovedText(workspace.Place{Ref: "fld_1"}, folderMove{files: []string{"x.go"}, count: 1, exact: true}); got != "Your folder changed: 1 file (x.go). Call update_files when you are ready, to take the changes into your files." {
		t.Errorf("one file: %q", got)
	}
}

// severalTurn is a running turn in workspace ws's copy of several folders.
func severalTurn(t *testing.T, q *Queue, r Runner, ws string, places ...workspace.Place) Job {
	t.Helper()
	j, _, err := q.Create(DefaultTeam, KindTurn, "k-"+ws, Spec{Harness: "claude", Folders: places,
		Isolate: true, Workspace: ids.WorkspaceID(ws), Prompt: "hi"}, Links{})
	if err != nil {
		t.Fatal(err)
	}
	_, a := take(t, q, r)
	if _, _, err := q.Start(r.ID, a.ID, a.Number, lease); err != nil {
		t.Fatal(err)
	}
	return j
}

// A workspace with several folders gets a note for each of its folders an
// apply moved, naming the folder and its files as its own copy holds them,
// whether the apply came from a workspace of one folder or of several (his
// call, 2026-11-30: a person who added a second folder lost the note).
func TestFolderMovedNotesEveryFolder(t *testing.T) {
	q, _ := open(t)
	r := runner(t, q, 8)
	const ask = " Call update_files when you are ready, to take the changes into your files."
	// w1 holds fld_1 and fld_2; w2 holds fld_2 as "api" and fld_1 as "web";
	// w3 holds fld_1 alone.
	severalTurn(t, q, r, "w1", workspace.Place{Name: "one", Ref: "fld_1"}, workspace.Place{Name: "two", Ref: "fld_2"})
	other := severalTurn(t, q, r, "w2", workspace.Place{Name: "api", Ref: "fld_2"}, workspace.Place{Name: "web", Ref: "fld_1"})
	single := copyTurn(t, q, r, "w3", "fld_1", true)

	// An apply of w1 that wrote in both its folders.
	apply := Job{Team: DefaultTeam, Kind: KindApply, Spec: Spec{Workspace: "w1"}}
	if err := q.FolderMoved(apply, []string{"one/a.go", "two/b.go", "two/c.go"}, 3); err != nil {
		t.Fatal(err)
	}
	notes := func(j Job) []string {
		got, _ := q.PendingNotes(DefaultTeam, j.Session)
		var out []string
		for _, n := range got {
			out = append(out, n.Text)
		}
		slices.Sort(out)
		return out
	}
	want := []string{"Your folder api changed: 2 files (api/b.go, api/c.go)." + ask, "Your folder web changed: 1 file (web/a.go)." + ask}
	if got := notes(other); !slices.Equal(got, want) {
		t.Fatalf("the copy of several folders got %q, want %q", got, want)
	}
	if got := notes(single); !slices.Equal(got, []string{"Your folder changed: 1 file (a.go)." + ask}) {
		t.Fatalf("the copy of one folder got %q", got)
	}

	// An apply of w3, one folder: w2 hears of its web folder only.
	apply = Job{Team: DefaultTeam, Kind: KindApply, Spec: Spec{Workspace: "w3"}}
	if err := q.FolderMoved(apply, []string{"d.go"}, 1); err != nil {
		t.Fatal(err)
	}
	if got := notes(other); len(got) != 3 || got[2] != "Your folder web changed: 1 file (web/d.go)."+ask {
		t.Fatalf("after w3's apply the copy of several folders got %q", got)
	}

	// A list cut short: no folder's count is known, and every folder of the
	// apply is named, one past the cut too.
	apply = Job{Team: DefaultTeam, Kind: KindApply, Spec: Spec{Workspace: "w1"}}
	if err := q.FolderMoved(apply, []string{"one/e.go"}, 50); err != nil {
		t.Fatal(err)
	}
	got := notes(other)
	for _, w := range []string{"Your folder web changed: 1 or more files (web/e.go, ...)." + ask, "Your folder api may have changed." + ask} {
		if !slices.Contains(got, w) {
			t.Errorf("after a cut list, missing %q in %q", w, got)
		}
	}
}

// A turn's own update is an update of its workspace, so it is never beside
// an apply of it (#211). From the turn's ask until it ends, the workspace is
// not applied or previewed: the turn's merges reach the record only at its
// end, and an apply recorded before a merge that read the folder without it
// would leave the merge's folder as the next apply's baseline, and that apply
// would write the earlier turn's files again over the person's edit. Once
// the turn has ended, the workspace is applied again.
func TestApplyWaitsForATurnThatTookInTheFolder(t *testing.T) {
	q, _ := open(t)
	rn := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Machine: conA})
	first := makeJob(t, q, Spec{Harness: "claude", FolderRef: refX, Machine: conA, Isolate: true})
	t1 := runJob(t, q, rn, Result{Changeset: hexOf('1')})
	next := makeJob(t, q, Spec{Harness: "claude", Session: ids.SessionID(first.Session), Isolate: true})
	nj, na := take(t, q, rn)
	if nj.ID != next.ID {
		t.Fatalf("took %s, want the next turn %s", nj.ID, next.ID)
	}
	if _, _, err := q.Start(rn.ID, na.ID, na.Number, lease); err != nil {
		t.Fatal(err)
	}
	ws := CopyKey(first.Spec.Workspace, first.Session)
	// Before the ask, an apply of the earlier turn does not wait.
	if busy, err := q.turnUpdating(DefaultTeam, ws); err != nil || busy {
		t.Fatalf("before the ask: updating %v, %v", busy, err)
	}
	if err := q.AskUpdate(DefaultTeam, nj.Turn); err != nil {
		t.Fatal(err)
	}
	if _, _, err := q.Apply(DefaultTeam, t1.Turn); !errors.Is(err, ErrUpdateInTurn) {
		t.Fatalf("apply while the turn takes in the folder: %v, want ErrUpdateInTurn", err)
	}
	if _, _, err := q.ApplyWorkspace(DefaultTeam, ws, "", nil); !errors.Is(err, ErrUpdateInTurn) {
		t.Fatalf("apply of the workspace: %v, want ErrUpdateInTurn", err)
	}
	if _, _, _, err := q.Preview(DefaultTeam, ws); !errors.Is(err, ErrUpdateInTurn) {
		t.Fatalf("preview: %v, want ErrUpdateInTurn", err)
	}
	b, _ := json.Marshal(Result{Changeset: hexOf('2')})
	if _, err := q.End(rn.ID, na.ID, na.Number, Finish{Status: Finished, Result: b}); err != nil {
		t.Fatal(err)
	}
	if _, created, err := q.ApplyWorkspace(DefaultTeam, ws, "", nil); err != nil || !created {
		t.Fatalf("apply once the turn ended: %v %v", created, err)
	}
}

// An ask waits for an apply of the workspace still running: the merge could
// read the folder before the apply's files are in, while the record will hold
// the apply first (#211). Once the apply has ended, the ask is taken, and
// asking to apply the same turn again answers the apply that covers it.
func TestAskUpdateWaitsForAnApply(t *testing.T) {
	q, _ := open(t)
	rn := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Machine: conA})
	first := makeJob(t, q, Spec{Harness: "claude", FolderRef: refX, Machine: conA, Isolate: true})
	t1 := runJob(t, q, rn, Result{Changeset: hexOf('1'), Checkpoint: "cp1"})
	next := makeJob(t, q, Spec{Harness: "claude", Session: ids.SessionID(first.Session), Isolate: true})
	nj, na := take(t, q, rn)
	if nj.ID != next.ID {
		t.Fatalf("took %s, want the next turn %s", nj.ID, next.ID)
	}
	if _, _, err := q.Start(rn.ID, na.ID, na.Number, lease); err != nil {
		t.Fatal(err)
	}
	ap, created, err := q.Apply(DefaultTeam, t1.Turn)
	if err != nil || !created {
		t.Fatalf("apply: %v %v", created, err)
	}
	if err := q.AskUpdate(DefaultTeam, nj.Turn); !errors.Is(err, ErrApplyBusy) {
		t.Fatalf("an ask while the apply runs: %v, want ErrApplyBusy", err)
	}
	endApply(t, q, rn, Finished, "", Result{Apply: &ApplyResult{Files: []string{"a.txt"}}})
	if err := q.AskUpdate(DefaultTeam, nj.Turn); err != nil {
		t.Fatalf("an ask once the apply ended: %v", err)
	}
	again, created, err := q.Apply(DefaultTeam, t1.Turn)
	if err != nil || created || again.ID != ap.ID {
		t.Fatalf("the same apply again: %s created %v (%v), want the apply %s", again.ID, created, err, ap.ID)
	}
}
