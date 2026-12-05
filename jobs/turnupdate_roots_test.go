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

// A turn's update_files merge is in the record when the turn ends, and a
// later apply names its two changesets by the record. The sweep reads what to
// keep from the jobs, so the finished turn's result keeps them: after the
// grace they must still be there, and Preview and Apply must still read them
// (#248).
func TestTurnUpdateChangesetsSurviveTheSweep(t *testing.T) {
	e := newOutcomeEnv(t)
	bs, err := blobs.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	put := func(file string) string {
		raw, _ := json.Marshal(workspace.Changeset{Space: "s", Checkpoint: file, Files: []workspace.FileChange{
			{Path: file, Now: &workspace.File{Hash: "h" + file, Size: 1, Mode: 0o644}}}})
		h, err := bs.PutBytes(raw)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	from, to, own, nobody := put("from"), put("to"), put("own"), put("nobody")

	if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Prompt: "x"}, queue.Links{}); err != nil {
		t.Fatal(err)
	}
	j, base := e.take(t, queue.KindTurn)
	res := queue.Result{Session: j.Session, Changeset: own, Changes: &workspace.Changes{Kind: workspace.KindSnapshot, From: "cp1", To: j.Turn},
		Updates: []queue.UpdateResult{{From: from, To: to, TheirsCheckpoint: "u.theirs", MergedCheckpoint: "u",
			Unresolved: []string{"a.txt"}, Left: []queue.LeftFile{{Path: "a.txt", Hash: "h"}}}}}
	if code := e.finish(t, base, queue.Finished, "", res); code != 200 {
		t.Fatalf("finish: %d", code)
	}
	ended := waitEnded(t, e.q, j.ID)
	if ended.State != queue.Finished {
		t.Fatalf("the job is %q, want finished", ended.State)
	}

	// The result keeps the two changesets of the merge and nothing of its
	// file lists: the record has those.
	kept, err := queue.ReadResult(ended.Result)
	if err != nil || len(kept.Updates) != 1 || kept.Updates[0].From != from || kept.Updates[0].To != to ||
		kept.Updates[0].Unresolved != nil || kept.Updates[0].Left != nil {
		t.Fatalf("the job's result keeps %+v (%v), want only the merge's from and to", kept.Updates, err)
	}
	roots, err := e.q.BlobRoots()
	if err != nil || !slices.Contains(roots.Changesets, from) || !slices.Contains(roots.Changesets, to) || !slices.Contains(roots.Changesets, own) {
		t.Fatalf("roots %v (%v), want the turn's changeset and the merge's from and to", roots.Changesets, err)
	}

	// Everything is older than the grace: only the changeset nothing names goes.
	then := time.Now().Add(-2 * time.Hour)
	filepath.Walk(bs.Dir(), func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			os.Chtimes(p, then, then)
		}
		return nil
	})
	if _, removed, err := NewSweeper(e.q, bs, nil).Once(context.Background()); err != nil || removed != 1 {
		t.Fatalf("swept %d (%v), want only the one nothing names", removed, err)
	}
	for name, h := range map[string]string{"from": from, "to": to, "own": own} {
		if !bs.Has(h) {
			t.Errorf("the sweep removed the %s changeset", name)
		}
	}
	if bs.Has(nobody) {
		t.Error("the sweep kept a changeset nothing names")
	}
}
