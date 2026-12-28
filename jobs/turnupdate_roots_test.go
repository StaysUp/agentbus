package jobs

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/staysup/agentbus/blobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/workspace"
)

// changesetStore is a blob store holding changesets of one file each.
type changesetStore struct {
	t  *testing.T
	bs *blobs.Store
}

func newChangesetStore(t *testing.T) changesetStore {
	t.Helper()
	bs, err := blobs.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return changesetStore{t, bs}
}

func (c changesetStore) put(b []byte) string {
	c.t.Helper()
	h, err := c.bs.PutBytes(b)
	if err != nil {
		c.t.Fatal(err)
	}
	return h
}

// changeset puts a changeset whose one file holds content, and answers it
// and the file's blob.
func (c changesetStore) changeset(path, content string) (cs, file string) {
	c.t.Helper()
	file = c.put([]byte(content))
	raw, err := json.Marshal(workspace.Changeset{Space: "s", Checkpoint: "cp", Files: []workspace.FileChange{
		{Path: path, Now: &workspace.File{Hash: file, Size: int64(len(content)), Mode: 0o644}}}})
	if err != nil {
		c.t.Fatal(err)
	}
	return c.put(raw), file
}

// age dates every blob two hours back, past the sweep's grace: the store's
// clock for this test, so nothing waits on the wall clock.
func (c changesetStore) age() {
	c.t.Helper()
	then := time.Now().Add(-2 * time.Hour)
	if err := filepath.Walk(c.bs.Dir(), func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			return os.Chtimes(p, then, then)
		}
		return err
	}); err != nil {
		c.t.Fatal(err)
	}
}

// The changesets of the updates a turn's agent made while it ran stay in
// control's store past the sweep's grace while the workspace is open: the
// update in force is the next apply's baseline, and a preview or apply
// reads both of its changesets (#248).
func TestTurnUpdatesOutliveTheSweep(t *testing.T) {
	ctx := context.Background()
	e := newOutcomeEnv(t)
	cs := newChangesetStore(t)
	from1, ff1 := cs.changeset("a.txt", "folder one\n")
	to1, ft1 := cs.changeset("a.txt", "merge one\n")
	from2, ff2 := cs.changeset("b.txt", "folder two\n")
	to2, ft2 := cs.changeset("b.txt", "merge two\n")
	turn, fturn := cs.changeset("d.txt", "turn\n")
	orphan := cs.put([]byte("nobody's"))

	if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Prompt: "x"}, queue.Links{}); err != nil {
		t.Fatal(err)
	}
	j, base := e.take(t, queue.KindTurn)
	res := queue.Result{Session: j.Session, Changeset: turn, Changes: &workspace.Changes{Kind: workspace.KindSnapshot, From: "cp1", To: j.Turn},
		Updates: []queue.UpdateResult{
			{From: from1, To: to1, TheirsCheckpoint: "u1.theirs", MergedCheckpoint: "u1"},
			{Conflicts: []string{"c.txt"}}, // took nothing in
			{From: from2, To: to2, TheirsCheckpoint: "u2.theirs", MergedCheckpoint: "u2"},
		}}
	if code := e.finish(t, base, queue.Finished, "", res); code != 200 {
		t.Fatalf("finish: %d", code)
	}
	if ended := waitEnded(t, e.q, j.ID); ended.State != queue.Finished {
		t.Fatalf("the job is %q, want finished", ended.State)
	}
	// The record's update in force is the turn's last one.
	if st, err := e.st.Applied(queue.CopyKey(j.Spec.Workspace, j.Session)); err != nil || st.Update == nil || st.Update.From != from2 || st.Update.To != to2 {
		t.Fatalf("the update in force: %+v (%v), want %s to %s", st.Update, err, from2, to2)
	}
	roots, err := e.q.BlobRoots()
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{turn, from1, to1, from2, to2} {
		if !slices.Contains(roots.Changesets, h) {
			t.Errorf("changeset %s is no blob root: %v", h, roots.Changesets)
		}
	}
	cs.age()
	if _, removed, err := NewSweeper(e.q, cs.bs, nil).Once(ctx); err != nil || removed != 1 {
		t.Fatalf("the sweep removed %d (%v), want only the blob nothing names", removed, err)
	}
	for _, h := range []string{turn, fturn, from1, ff1, to1, ft1, from2, ff2, to2, ft2} {
		if !cs.bs.Has(h) {
			t.Errorf("blob %s was swept", h)
		}
	}
	if cs.bs.Has(orphan) {
		t.Error("the blob nothing names was kept")
	}
}
