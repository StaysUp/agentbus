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
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/workspace"
)

// Live reaches every file and tree under a snapshot, and every file a
// changeset names; a sweep then removes only what none reaches.
func TestLiveAndSweep(t *testing.T) {
	ctx := context.Background()
	st, _ := blobs.Open(t.TempDir())
	put := func(b []byte) string {
		h, err := st.PutBytes(b)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	a, b, c, other := put([]byte("a")), put([]byte("b")), put([]byte("c")), put([]byte("nobody's"))
	sub := put(workspace.EncodeTree([]workspace.TreeEntry{{Name: "b.txt", Hash: b, Mode: 0o644, Size: 1}}))
	top := put(workspace.EncodeTree([]workspace.TreeEntry{{Name: "a.txt", Hash: a, Mode: 0o644, Size: 1},
		{Name: "sub", Dir: true, Hash: sub, Count: 1}}))
	csb, _ := json.Marshal(workspace.Changeset{Space: "s", Checkpoint: "t", Files: []workspace.FileChange{
		{Path: "c.txt", Now: &workspace.File{Hash: c, Size: 1, Mode: 0o644}}}})
	cs := put(csb)
	times := put([]byte("times"))
	missing := "ab" + top[2:] // a root no longer held reaches nothing
	live, err := Live(ctx, st, queue.BlobRoots{Trees: []string{top, missing}, Changesets: []string{cs}, Blobs: []string{times}})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{a, b, c, sub, top, cs, times} {
		if !live[h] {
			t.Fatalf("%s not live", h)
		}
	}
	if live[other] {
		t.Fatal("a blob nothing names is live")
	}
	// Everything old: only the one nothing names goes.
	then := time.Now().Add(-2 * time.Hour)
	filepath.Walk(st.Dir(), func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			os.Chtimes(p, then, then)
		}
		return nil
	})
	if _, removed, err := st.Sweep(ctx, func(h string) bool { return live[h] }, time.Hour); err != nil || removed != 1 || st.Has(other) {
		t.Fatalf("removed %d: %v", removed, err)
	}
	// A changeset held but not one: nothing is swept.
	bad := put([]byte("not json"))
	if _, err := Live(ctx, st, queue.BlobRoots{Changesets: []string{bad}}); err == nil {
		t.Fatal("a changeset that is not one was read")
	}
}

// A file whose bytes are a tree's does not stop that tree being read.
func TestLiveTreeThatIsAlsoAFile(t *testing.T) {
	ctx := context.Background()
	st, _ := blobs.Open(t.TempDir())
	leaf, _ := st.PutBytes([]byte("leaf"))
	subBytes := workspace.EncodeTree([]workspace.TreeEntry{{Name: "leaf.txt", Hash: leaf, Mode: 0o644, Size: 4}})
	sub, _ := st.PutBytes(subBytes)
	// The file comes first in the walk: a.txt holds sub's bytes.
	top, _ := st.PutBytes(workspace.EncodeTree([]workspace.TreeEntry{{Name: "a.txt", Hash: sub, Mode: 0o644, Size: int64(len(subBytes))},
		{Name: "z", Dir: true, Hash: sub, Count: 1}}))
	other, _ := st.PutBytes(workspace.EncodeTree([]workspace.TreeEntry{{Name: "a.txt", Hash: sub, Mode: 0o644, Size: int64(len(subBytes))}}))
	live, err := Live(ctx, st, queue.BlobRoots{Trees: []string{other, top}})
	if err != nil || !live[leaf] {
		t.Fatalf("the leaf under a tree that is also a file is not live: %v", err)
	}
}

// Regression test for #248: in-turn update_files changesets (From, To) and
// their referenced file blobs must remain in BlobRoots after keepOutcomes and
// survive Sweeper.Once past SweepGrace until the workspace closes.
func TestTurnUpdatesKeptAcrossSweep(t *testing.T) {
	ctx := context.Background()
	e := newOutcomeEnv(t)
	bs, err := blobs.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	putBytes := func(b []byte) string {
		t.Helper()
		h, err := bs.PutBytes(b)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	putChangeset := func(space, cp, path, body string) (csHash, fileHash string) {
		t.Helper()
		fileHash = putBytes([]byte(body))
		raw, err := json.Marshal(workspace.Changeset{
			Space:      space,
			Checkpoint: cp,
			Files: []workspace.FileChange{{
				Path: path,
				Now:  &workspace.File{Hash: fileHash, Size: int64(len(body)), Mode: 0o644},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return putBytes(raw), fileHash
	}

	if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Prompt: "x"}, queue.Links{}); err != nil {
		t.Fatal(err)
	}
	j, base := e.take(t, queue.KindTurn)

	csFrom, fFrom := putChangeset(j.Session, "update.1.theirs", "from.txt", "from-body")
	csTo, fTo := putChangeset(j.Session, "update.1", "to.txt", "to-body")
	csTurn, fTurn := putChangeset(j.Session, j.Turn, "turn.txt", "turn-body")
	orphan := putBytes([]byte("orphan-blob"))

	res := queue.Result{
		Session:   j.Session,
		Changeset: csTurn,
		Changes:   &workspace.Changes{Kind: workspace.KindSnapshot, From: "cp1", To: j.Turn},
		Updates: []queue.UpdateResult{{
			From:             csFrom,
			To:               csTo,
			TheirsCheckpoint: "update.1.theirs",
			MergedCheckpoint: "update.1",
			Unresolved:       []string{"a.txt"},
			Left:             []queue.LeftFile{{Path: "a.txt", Hash: "h"}},
		}},
	}
	resBytes, _ := json.Marshal(res)
	if code := send(t, e.srv, e.tok, "POST", base+"/finish", FinishCall{
		Number:    1,
		Status:    queue.Finished,
		Session:   j.Session,
		Result:    resBytes,
		Workspace: &queue.Workspace{Kind: queue.WorkspaceCopy, Folder: "s"},
	}, nil); code != 200 {
		t.Fatalf("finish: %d", code)
	}
	ended := waitEnded(t, e.q, j.ID)
	if ended.Ended == nil || ended.State != queue.Finished {
		t.Fatalf("job ended=%v state=%q, want non-nil ended and finished", ended.Ended, ended.State)
	}

	kept, err := queue.ReadResult(ended.Result)
	if err != nil {
		t.Fatal(err)
	}
	wantUpdates := []queue.UpdateResult{{From: csFrom, To: csTo}}
	if !slices.EqualFunc(kept.Updates, wantUpdates, func(a, b queue.UpdateResult) bool {
		return a.From == b.From && a.To == b.To &&
			a.TheirsCheckpoint == "" && a.MergedCheckpoint == "" &&
			len(a.Unresolved) == 0 && len(a.Left) == 0 && len(a.Folded) == 0
	}) {
		t.Fatalf("kept Updates = %+v, want %+v (trimmed)", kept.Updates, wantUpdates)
	}

	roots, err := e.q.BlobRoots()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{csFrom, csTo, csTurn} {
		if !slices.Contains(roots.Changesets, want) {
			t.Fatalf("%s missing from BlobRoots: %+v", want, roots.Changesets)
		}
	}

	// Age all blobs past SweepGrace (1h) and run Sweeper.Once.
	then := time.Now().Add(-2 * time.Hour)
	if err := filepath.Walk(bs.Dir(), func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			return os.Chtimes(p, then, then)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	sw := NewSweeper(e.q, bs, nil)
	if _, removed, err := sw.Once(ctx); err != nil || removed != 1 {
		t.Fatalf("Sweeper.Once removed=%d err=%v, want removed=1", removed, err)
	}
	for _, h := range []string{csFrom, csTo, csTurn, fFrom, fTo, fTurn} {
		if !bs.Has(h) {
			t.Fatalf("live blob %s was swept", h)
		}
	}
	if bs.Has(orphan) {
		t.Fatalf("orphan blob %s was not swept", orphan)
	}

	// Once the workspace closes, the roots are dropped and Sweeper.Once removes them.
	if _, err := e.q.CloseSession(queue.DefaultTeam, ids.WorkspaceID(j.Session)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := sw.Once(ctx); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{csFrom, csTo, csTurn, fFrom, fTo, fTurn} {
		if bs.Has(h) {
			t.Fatalf("closed-workspace blob %s was not swept", h)
		}
	}
}

// Regression test for upgrading a pre-0.6.12 (v0.6.11) workspace whose
// in-turn update history was recorded in workspace.updated events while
// res.Updates on the ended turn job was cleared: MigrateUpdateRoots must
// restore From/To before startup Sweeper.Once runs so aged update blobs
// survive for Preview and Apply until the workspace closes.
func TestMigrateUpdateRootsPreservesV0611Updates(t *testing.T) {
	ctx := context.Background()
	e := newOutcomeEnv(t)
	bs, err := blobs.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	putBytes := func(b []byte) string {
		t.Helper()
		h, err := bs.PutBytes(b)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	putChangeset := func(space, cp, path, body string) (csHash, fileHash string) {
		t.Helper()
		fileHash = putBytes([]byte(body))
		raw, err := json.Marshal(workspace.Changeset{
			Space:      space,
			Checkpoint: cp,
			Files: []workspace.FileChange{{
				Path: path,
				Now:  &workspace.File{Hash: fileHash, Size: int64(len(body)), Mode: 0o644},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return putBytes(raw), fileHash
	}

	if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Prompt: "x"}, queue.Links{}); err != nil {
		t.Fatal(err)
	}
	j, base := e.take(t, queue.KindTurn)

	csFrom, fFrom := putChangeset(j.Session, "update.1.theirs", "c.txt", "before the update\n")
	csTo, fTo := putChangeset(j.Session, "update.1", "d.txt", "second turn\n")
	csTurn, fTurn := putChangeset(j.Session, j.Turn, "d.txt", "second turn\n")
	orphan := putBytes([]byte("orphan-blob"))

	// Finish the turn WITHOUT Updates on the job result (simulating v0.6.11
	// having cleared res.Updates = nil), while recording workspace.updated in
	// events.db as v0.6.11 did.
	resBytes, _ := json.Marshal(queue.Result{
		Session:   j.Session,
		Changeset: csTurn,
		Changes:   &workspace.Changes{Kind: workspace.KindSnapshot, From: "cp1", To: j.Turn},
	})
	if code := send(t, e.srv, e.tok, "POST", base+"/finish", FinishCall{
		Number:    1,
		Status:    queue.Finished,
		Session:   j.Session,
		Result:    resBytes,
		Workspace: &queue.Workspace{Kind: queue.WorkspaceCopy, Folder: "s"},
	}, nil); code != 200 {
		t.Fatalf("finish: %d", code)
	}
	ended := waitEnded(t, e.q, j.ID)
	if ended.Ended == nil || ended.State != queue.Finished {
		t.Fatalf("job ended=%v state=%q, want non-nil ended and finished", ended.Ended, ended.State)
	}
	if _, err := e.st.AppendOnce(event.Event{
		ID:        turnUpdateID(ended, 0),
		Kind:      event.WorkspaceUpdated,
		Time:      time.Now().UTC(),
		Workspace: ended.Session,
		Session:   ended.Session,
		Turn:      ended.Turn,
		Updated: &event.Updated{
			Result:           "updated",
			From:             csFrom,
			To:               csTo,
			TheirsCheckpoint: "update.1.theirs",
			MergedCheckpoint: "update.1",
			By:               &event.By{Kind: "turn", Session: ended.Session, Turn: ended.Turn},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Age all blobs past SweepGrace (1h), as happens before upgrading to 0.6.12.
	then := time.Now().Add(-2 * time.Hour)
	if err := filepath.Walk(bs.Dir(), func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			return os.Chtimes(p, then, then)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Run startup migration before Sweeper.Once (matching cmd/agentbus/main.go).
	n, err := MigrateUpdateRoots(e.st, e.q)
	if err != nil || n != 1 {
		t.Fatalf("MigrateUpdateRoots = (%d, %v), want (1, nil)", n, err)
	}
	if n2, err := MigrateUpdateRoots(e.st, e.q); err != nil || n2 != 0 {
		t.Fatalf("second MigrateUpdateRoots = (%d, %v), want (0, nil)", n2, err)
	}

	sw := NewSweeper(e.q, bs, nil)
	if _, removed, err := sw.Once(ctx); err != nil || removed != 1 {
		t.Fatalf("Sweeper.Once removed=%d err=%v, want removed=1", removed, err)
	}
	for _, h := range []string{csFrom, csTo, csTurn, fFrom, fTo, fTurn} {
		if !bs.Has(h) {
			t.Fatalf("v0.6.11 update blob %s was swept", h)
		}
	}
	if bs.Has(orphan) {
		t.Fatalf("orphan blob %s was not swept", orphan)
	}

	// Applied state still resolves and blobs remain readable until close.
	stApplied, err := e.st.Applied(ids.WorkspaceID(ended.Session))
	if err != nil {
		t.Fatal(err)
	}
	if stApplied.Update == nil || stApplied.Update.From != csFrom || stApplied.Update.To != csTo {
		t.Fatalf("Applied.Update = %+v, want From=%s To=%s", stApplied.Update, csFrom, csTo)
	}

	if _, err := e.q.CloseSession(queue.DefaultTeam, ids.WorkspaceID(ended.Session)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := sw.Once(ctx); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{csFrom, csTo, csTurn, fFrom, fTo, fTurn} {
		if bs.Has(h) {
			t.Fatalf("closed-workspace blob %s was not swept", h)
		}
	}
}

type stubUpdateEventReader struct {
	recs []store.Record
}

func (r stubUpdateEventReader) Page(after int64, _ store.Filter, _ int, _ int) ([]store.Record, bool, error) {
	if after > 0 {
		return nil, false, nil
	}
	return r.recs, false, nil
}

// Regression test: an own-turn non-workspace.updated event (such as
// context.added) carrying an extra Updated field must never be selected by
// store.Page(Kinds: [workspace.updated]) or consumed by MigrateUpdateRoots.
func TestMigrateUpdateRootsIgnoresNonUpdateKinds(t *testing.T) {
	ctx := context.Background()
	e := newOutcomeEnv(t)
	bs, err := blobs.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	putBytes := func(b []byte) string {
		t.Helper()
		h, err := bs.PutBytes(b)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	putChangeset := func(space, cp, path, body string) string {
		t.Helper()
		fh := putBytes([]byte(body))
		raw, err := json.Marshal(workspace.Changeset{
			Space:      space,
			Checkpoint: cp,
			Files: []workspace.FileChange{{
				Path: path,
				Now:  &workspace.File{Hash: fh, Size: int64(len(body)), Mode: 0o644},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return putBytes(raw)
	}

	if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Prompt: "x"}, queue.Links{}); err != nil {
		t.Fatal(err)
	}
	j, base := e.take(t, queue.KindTurn)

	fakeFrom := putChangeset(j.Session, "fake.from", "a.txt", "fake from\n")
	fakeTo := putChangeset(j.Session, "fake.to", "b.txt", "fake to\n")
	csTurn := putChangeset(j.Session, j.Turn, "c.txt", "turn\n")

	resBytes, _ := json.Marshal(queue.Result{
		Session:   j.Session,
		Changeset: csTurn,
		Changes:   &workspace.Changes{Kind: workspace.KindSnapshot, From: "cp1", To: j.Turn},
	})
	if code := send(t, e.srv, e.tok, "POST", base+"/finish", FinishCall{
		Number:    1,
		Status:    queue.Finished,
		Session:   j.Session,
		Result:    resBytes,
		Workspace: &queue.Workspace{Kind: queue.WorkspaceCopy, Folder: "s"},
	}, nil); code != 200 {
		t.Fatalf("finish: %d", code)
	}
	ended := waitEnded(t, e.q, j.ID)
	if ended.Ended == nil || ended.State != queue.Finished {
		t.Fatalf("job ended=%v state=%q, want non-nil ended and finished", ended.Ended, ended.State)
	}

	// Record an own-turn context.added event carrying an extra Updated payload.
	spoofed := event.Event{
		ID:      "evt_ctx_spoofed",
		Kind:    event.ContextAdded,
		Time:    time.Now().UTC(),
		Session: ended.Session,
		Turn:    ended.Turn,
		Text:    "context",
		Updated: &event.Updated{
			Result: "updated",
			From:   fakeFrom,
			To:     fakeTo,
		},
	}
	if _, err := e.st.AppendOnce(spoofed); err != nil {
		t.Fatal(err)
	}

	// Even if a reader ignores Filter.Kinds and returns the context.added record,
	// MigrateUpdateRoots must reject it by kind before consuming Updated.
	spoofedRaw, err := json.Marshal(spoofed)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := MigrateUpdateRoots(stubUpdateEventReader{recs: []store.Record{{
		Seq:  1,
		Kind: event.ContextAdded,
		Data: spoofedRaw,
	}}}, e.q); err != nil || n != 0 {
		t.Fatalf("MigrateUpdateRoots(stub) = (%d, %v), want (0, nil)", n, err)
	}

	// Against the real store, global kind filtering also excludes context.added.
	if n, err := MigrateUpdateRoots(e.st, e.q); err != nil || n != 0 {
		t.Fatalf("MigrateUpdateRoots(store) = (%d, %v), want (0, nil)", n, err)
	}

	// Age blobs past SweepGrace: fakeFrom/fakeTo must NOT be rooted and must be swept.
	then := time.Now().Add(-2 * time.Hour)
	if err := filepath.Walk(bs.Dir(), func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			return os.Chtimes(p, then, then)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sw := NewSweeper(e.q, bs, nil)
	if _, _, err := sw.Once(ctx); err != nil {
		t.Fatal(err)
	}
	if bs.Has(fakeFrom) || bs.Has(fakeTo) {
		t.Fatalf("non-workspace.updated event rooted blobs: fakeFrom=%v fakeTo=%v", bs.Has(fakeFrom), bs.Has(fakeTo))
	}
	if !bs.Has(csTurn) {
		t.Fatalf("turn changeset %s was swept", csTurn)
	}
}
