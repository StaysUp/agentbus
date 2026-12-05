package connector

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/staysup/agentbus/queue"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/blobs"
	"github.com/staysup/agentbus/folders"
	"github.com/staysup/agentbus/workspace"
)

func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for p, c := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func text(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return "<missing>"
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// newConnector owns folder, with its own store.
func newConnector(t *testing.T, folder string) (*Connector, string) {
	t.Helper()
	dir := t.TempDir()
	reg, err := folders.Open(filepath.Join(dir, "folders.json"))
	if err != nil {
		t.Fatal(err)
	}
	ref, err := reg.Register(folder)
	if err != nil {
		t.Fatal(err)
	}
	st, err := blobs.Open(filepath.Join(dir, "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	return &Connector{Folders: reg, Store: st, State: filepath.Join(dir, "state")}, ref
}

// Equal files are an equal snapshot id, on any machine and whatever their
// times; one changed byte is another. Every file and tree is in the store.
func TestSnapshotIsContentAddressed(t *testing.T) {
	files := map[string]string{"a.txt": "a", "sub/b.txt": "b", "sub/deep/c.txt": "c"}
	one, two := t.TempDir(), t.TempDir()
	write(t, one, files)
	write(t, two, files)
	old := time.Now().Add(-48 * time.Hour)
	os.Chtimes(filepath.Join(two, "a.txt"), old, old)
	if err := os.Symlink("a.txt", filepath.Join(one, "link")); err != nil {
		t.Fatal(err)
	}
	os.Symlink("a.txt", filepath.Join(two, "link"))
	c1, r1 := newConnector(t, one)
	c2, r2 := newConnector(t, two)
	s1, err := c1.Snapshot(context.Background(), r1)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := c2.Snapshot(context.Background(), r2)
	if err != nil {
		t.Fatal(err)
	}
	if s1.ID != s2.ID || s1.Files != 4 {
		t.Fatalf("snapshots %+v and %+v of equal files", s1, s2)
	}
	// Every tree, down from the top, and every file is a blob.
	var walk func(h string)
	walk = func(h string) {
		b, err := blobs.ReadAll(context.Background(), c1.Store, h, 1<<20)
		if err != nil {
			t.Fatalf("tree %s: %v", h, err)
		}
		es, err := workspace.DecodeTree(b)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range es {
			if e.Dir {
				walk(e.Hash)
			} else if !c1.Store.Has(e.Hash) {
				t.Errorf("no blob of %s", e.Name)
			}
		}
	}
	walk(s1.ID)
	write(t, two, map[string]string{"sub/deep/c.txt": "C"})
	if s3, err := c2.Snapshot(context.Background(), r2); err != nil || s3.ID == s1.ID {
		t.Fatalf("a changed file kept the id: %+v %v", s3, err)
	}
}

// changeset puts cs in c's store and answers its blob, with a blob of each
// file it names now.
func putChangeset(t *testing.T, c *Connector, cs workspace.Changeset, contents map[string]string) string {
	t.Helper()
	for _, b := range contents {
		if _, err := c.Store.PutBytes([]byte(b)); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := json.Marshal(cs)
	h, err := c.Store.PutBytes(b)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func fileOf(content string, mode os.FileMode) *workspace.File {
	return &workspace.File{Size: int64(len(content)), Mode: mode, Hash: workspace.TreeHash([]byte(content))}
}

// Apply goes from one changeset to another: up to turn 2 from the base
// applies both turns at once; from turn 1 to turn 2 applies turn 2 alone.
func TestApplyUpToATurn(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, map[string]string{"a.txt": "one\n", "b.txt": "b\n"})
	c, ref := newConnector(t, folder)
	base := map[string]*workspace.File{"a.txt": fileOf("one\n", 0o644), "b.txt": fileOf("b\n", 0o644)}
	// Turn 1 changed a.txt and added n.txt; turn 2 changed a.txt again,
	// removed n.txt and b.txt.
	t1 := putChangeset(t, c, workspace.Changeset{Space: "job_1", Checkpoint: "t1", Files: []workspace.FileChange{
		{Path: "a.txt", Base: base["a.txt"], Now: fileOf("one\np1\n", 0o644)},
		{Path: "n.txt", Now: fileOf("n\n", 0o644)},
	}}, map[string]string{"a1": "one\np1\n", "n": "n\n"})
	t2 := putChangeset(t, c, workspace.Changeset{Space: "job_1", Checkpoint: "t2", Files: []workspace.FileChange{
		{Path: "a.txt", Base: base["a.txt"], Now: fileOf("one\np1\np2\n", 0o644)},
		{Path: "b.txt", Base: base["b.txt"]},
	}}, map[string]string{"a2": "one\np1\np2\n"})
	got, err := c.Apply(context.Background(), ref, "", t2)
	if err != nil || len(got.Files) != 2 {
		t.Fatalf("apply up to turn 2: %+v %v", got, err)
	}
	if text(t, filepath.Join(folder, "a.txt"))+text(t, filepath.Join(folder, "b.txt"))+text(t, filepath.Join(folder, "n.txt")) !=
		"one\np1\np2\n<missing><missing>" {
		t.Fatal("the folder is not as turn 2 left the copy")
	}
	// From turn 1: a folder as turn 1 left it gets turn 2's changes.
	folder2 := t.TempDir()
	write(t, folder2, map[string]string{"a.txt": "one\np1\n", "b.txt": "b\n", "n.txt": "n\n"})
	c2, ref2 := newConnector(t, folder2)
	c2.Store = c.Store
	got, err = c2.Apply(context.Background(), ref2, t1, t2)
	if err != nil || len(got.Files) != 3 {
		t.Fatalf("apply from turn 1 to turn 2: %+v %v", got, err)
	}
	if text(t, filepath.Join(folder2, "a.txt"))+text(t, filepath.Join(folder2, "n.txt")) != "one\np1\np2\n<missing>" {
		t.Fatal("turn 2 is not applied over turn 1")
	}
}

// All or nothing: one file changed in the folder refuses every file, with
// why; and a file whose content the store lacks writes nothing either.
func TestApplyAllOrNothing(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, map[string]string{"a.txt": "one\n", "b.txt": "b\n"})
	c, ref := newConnector(t, folder)
	cs := workspace.Changeset{Space: "job_1", Checkpoint: "t1", Files: []workspace.FileChange{
		{Path: "a.txt", Base: fileOf("one\n", 0o644), Now: fileOf("A\n", 0o644)},
		{Path: "b.txt", Base: fileOf("b\n", 0o644), Now: fileOf("B\n", 0o644)},
		{Path: "new/n.txt", Now: fileOf("n\n", 0o644)},
	}}
	h := putChangeset(t, c, cs, map[string]string{"a": "A\n", "b": "B\n", "n": "n\n"})
	write(t, folder, map[string]string{"b.txt": "mine\n"})
	_, err := c.Apply(context.Background(), ref, "", h)
	var cf *Conflict
	if !errors.As(err, &cf) || len(cf.Files) != 1 || cf.Files[0].Path != "b.txt" || cf.Files[0].Why != WhyChanged {
		t.Fatalf("apply over a change: %v", err)
	}
	if text(t, filepath.Join(folder, "a.txt")) != "one\n" || text(t, filepath.Join(folder, "new", "n.txt")) != "<missing>" {
		t.Fatal("a refused apply wrote")
	}
	// The person's change undone; the store loses n.txt's content.
	write(t, folder, map[string]string{"b.txt": "b\n"})
	os.Remove(c.Store.Path(workspace.TreeHash([]byte("n\n"))))
	if _, err := c.Apply(context.Background(), ref, "", h); !errors.Is(err, ErrChangeset) {
		t.Fatalf("apply with a file missing from the store: %v", err)
	}
	if text(t, filepath.Join(folder, "a.txt")) != "one\n" || text(t, filepath.Join(folder, "b.txt")) != "b\n" {
		t.Fatal("an apply that could not stage every file wrote")
	}
	entries, _ := os.ReadDir(folder)
	for _, e := range entries {
		if e.Name() != "a.txt" && e.Name() != "b.txt" {
			t.Errorf("left in the folder: %s", e.Name())
		}
	}
}

// A changeset from a copy with more files than a checkpoint holds lists only
// part of the changes, so applying it would write part of the turn and say
// applied. Apply and its preview refuse it, whichever end is cut, the first
// apply from the base included, and write nothing.
func TestApplyRefusesATruncatedChangeset(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, map[string]string{"a.txt": "one\n"})
	c, ref := newConnector(t, folder)
	files := []workspace.FileChange{{Path: "a.txt", Base: fileOf("one\n", 0o644), Now: fileOf("A\n", 0o644)}}
	whole := putChangeset(t, c, workspace.Changeset{Space: "job_1", Checkpoint: "t1", Files: files},
		map[string]string{"a": "A\n"})
	cut := putChangeset(t, c, workspace.Changeset{Space: "job_1", Checkpoint: "t2", Files: files, Truncated: true}, nil)
	for _, tc := range []struct{ name, from, to string }{
		{"to a cut checkpoint from the base", "", cut},
		{"to a cut checkpoint from a whole one", whole, cut},
		{"from a cut checkpoint", cut, whole},
	} {
		if _, err := c.Apply(context.Background(), ref, tc.from, tc.to); !errors.Is(err, ErrTruncated) {
			t.Errorf("apply %s: %v, want ErrTruncated", tc.name, err)
		}
		if _, err := c.Preview(context.Background(), ref, tc.from, tc.to); !errors.Is(err, ErrTruncated) {
			t.Errorf("preview %s: %v, want ErrTruncated", tc.name, err)
		}
		if got := text(t, filepath.Join(folder, "a.txt")); got != "one\n" {
			t.Fatalf("apply %s wrote: a.txt is %q", tc.name, got)
		}
	}
}

// A mode the person changed in the folder is a local change, as a content
// change is: an apply reports it instead of writing the turn's mode over it,
// and its preview reports the same conflict. The turn's own chmod still
// lands on a file the person left alone, and an apply over a file already
// at the target does nothing.
func TestApplyConflictingPermissions(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, map[string]string{"s.sh": "x\n"})
	c, ref := newConnector(t, folder)
	base := fileOf("x\n", 0o644)
	cs := putChangeset(t, c, workspace.Changeset{Space: "job_1", Checkpoint: "t1", Files: []workspace.FileChange{
		{Path: "s.sh", Base: base, Now: fileOf("x\n", 0o755)},
	}}, map[string]string{"s": "x\n"})

	// The file is as the base left it: only the copy changed its mode, and
	// the apply's chmod lands.
	if _, err := c.Apply(context.Background(), ref, "", cs); err != nil {
		t.Fatalf("apply over an untouched file: %v", err)
	}
	if fi, _ := os.Lstat(filepath.Join(folder, "s.sh")); fi.Mode().Perm() != 0o755 {
		t.Fatalf("mode %v, want the turn's 0755", fi.Mode().Perm())
	}
	// Applied again there is nothing to do.
	if got, err := c.Apply(context.Background(), ref, "", cs); err != nil || len(got.Files) != 0 {
		t.Fatalf("apply over the target state: %+v %v", got, err)
	}

	// Back at the base but for the person's own chmod: the turn wants 0755
	// over the local 0600, and that is a conflict, not a write over it.
	write(t, folder, map[string]string{"s.sh": "x\n"})
	os.Chmod(filepath.Join(folder, "s.sh"), 0o600)
	_, err := c.Apply(context.Background(), ref, "", cs)
	var cf *Conflict
	if !errors.As(err, &cf) || len(cf.Files) != 1 || cf.Files[0].Path != "s.sh" || cf.Files[0].Why != WhyChanged {
		t.Fatalf("apply over a local chmod: %v", err)
	}
	if fi, _ := os.Lstat(filepath.Join(folder, "s.sh")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("a refused apply chmod'ed to %v", fi.Mode().Perm())
	}
	p, err := Jobs{Connector: c}.PreviewJob(context.Background(), []workspace.Place{{Ref: ref}}, "", nil, cs, false)
	if err != nil || len(p.Conflicts) != 1 || p.Conflicts[0].Path != "s.sh" || p.Conflicts[0].Why != WhyChanged {
		t.Fatalf("preview over a local chmod: conflicts %+v err %v", p.Conflicts, err)
	}

	// The same for new content: a file still holding the base's bytes but
	// the person's mode is changed, and the apply does not lose it.
	both := putChangeset(t, c, workspace.Changeset{Space: "job_1", Checkpoint: "t2", Files: []workspace.FileChange{
		{Path: "s.sh", Base: base, Now: fileOf("y\n", 0o644)},
	}}, map[string]string{"s2": "y\n"})
	if _, err := c.Apply(context.Background(), ref, "", both); !errors.As(err, &cf) || cf.Files[0].Why != WhyChanged {
		t.Fatalf("apply of new content over a local chmod: %v", err)
	}
	if text(t, filepath.Join(folder, "s.sh")) != "x\n" {
		t.Fatal("a refused apply wrote")
	}
}

// Lend reads a file only while it is as the copy's base recorded it.
func TestLend(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, map[string]string{"a.txt": "one\n"})
	c, ref := newConnector(t, folder)
	fi, _ := os.Lstat(filepath.Join(folder, "a.txt"))
	f := workspace.File{Size: fi.Size(), Mode: fi.Mode(), ModTime: fi.ModTime().UnixNano()}
	r, same, ok := c.Lend(ref, "a.txt", f, time.Now().Add(time.Minute).UnixNano())
	if !ok {
		t.Fatal("not lent")
	}
	r.Close()
	if !same() {
		t.Fatal("not the same")
	}
	write(t, folder, map[string]string{"a.txt": "two!\n"})
	if _, _, ok := c.Lend(ref, "a.txt", f, time.Now().Add(time.Minute).UnixNano()); ok {
		t.Fatal("lent a changed file")
	}
	if _, _, ok := c.Lend("fld_0000000000000000", "a.txt", f, time.Now().Add(time.Minute).UnixNano()); ok {
		t.Fatal("lent from a folder it does not own")
	}
	if _, _, ok := c.Lend(ref, "../a.txt", f, time.Now().Add(time.Minute).UnixNano()); ok {
		t.Fatal("lent from outside the folder")
	}
}

// A regular file holding a link's bytes is not that link: the apply makes
// the link.
func TestApplyLinkOverItsBytes(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, map[string]string{"l": "link:a.txt"})
	c, ref := newConnector(t, folder)
	h := workspace.TreeHash(workspace.LinkContent("a.txt"))
	link := &workspace.File{Hash: h, Mode: os.ModeSymlink | 0o777, Size: 5}
	cs := putChangeset(t, c, workspace.Changeset{Space: "s", Checkpoint: "t1", Files: []workspace.FileChange{
		{Path: "l", Base: &workspace.File{Hash: h, Mode: 0o644, Size: 10}, Now: link}}}, map[string]string{"l": "link:a.txt"})
	if _, err := c.Apply(context.Background(), ref, "", cs); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(filepath.Join(folder, "l")); err != nil || target != "a.txt" {
		t.Fatalf("l is not the link: %q %v", target, err)
	}
}

// A stopped job stops: a snapshot takes nothing, an apply writes nothing.
func TestStoppedJobsStop(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, map[string]string{"a.txt": "one\n"})
	c, ref := newConnector(t, folder)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Snapshot(ctx, ref); err == nil {
		t.Fatal("a stopped snapshot answered")
	}
	cs := putChangeset(t, c, workspace.Changeset{Space: "s", Checkpoint: "t1", Files: []workspace.FileChange{
		{Path: "a.txt", Base: fileOf("one\n", 0o644), Now: fileOf("two\n", 0o644)}}}, map[string]string{"a": "two\n"})
	if _, err := c.Apply(ctx, ref, "", cs); err == nil || text(t, filepath.Join(folder, "a.txt")) != "one\n" {
		t.Fatalf("a stopped apply: %v, a.txt %q", err, text(t, filepath.Join(folder, "a.txt")))
	}
}

// A file that still holds the markers an update's merge left is refused, as a
// conflict with why, and nothing is written -- whatever its path, so a file the
// person renamed after the merge is caught too (review finding, 2026-11-24).
// git's own markers, as a doc shows them, are not the merge's and apply. Once
// the agent combined the file, the same apply writes it.
func TestApplyRefusesMergeMarkers(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, map[string]string{"a.txt": "one\n", "doc.md": "d\n"})
	c, ref := newConnector(t, folder)
	j := Jobs{Connector: c}
	ours := "<<<<<<< this session\nOURS\n=======\nTHEIRS\n>>>>>>> your folder\n"
	gits := "<<<<<<< HEAD\nx\n=======\ny\n>>>>>>> main\n"
	base := map[string]*workspace.File{"a.txt": fileOf("one\n", 0o644), "doc.md": fileOf("d\n", 0o644)}
	marked := putChangeset(t, c, workspace.Changeset{Space: "job_1", Checkpoint: "m", Files: []workspace.FileChange{
		{Path: "a.txt", Base: base["a.txt"]},
		{Path: "renamed.txt", Now: fileOf(ours, 0o644)},
		{Path: "doc.md", Base: base["doc.md"], Now: fileOf(gits, 0o644)},
	}}, map[string]string{"m": ours, "g": gits})
	p, err := j.PreviewJob(context.Background(), []workspace.Place{{Ref: ref}}, "", nil, marked, true)
	if err != nil || len(p.Conflicts) != 1 || p.Conflicts[0].Path != "renamed.txt" || p.Conflicts[0].Why != WhyMarkers || !p.Conflicts[0].Markers {
		t.Fatalf("preview with markers: conflicts %+v err %v, want renamed.txt %q", p.Conflicts, err, WhyMarkers)
	}
	_, conflicts, _, err := j.ApplyJob(context.Background(), []workspace.Place{{Ref: ref}}, "", nil, marked, true)
	if err != nil || len(conflicts) != 1 || conflicts[0].Path != "renamed.txt" || !conflicts[0].Markers {
		t.Fatalf("apply with markers: conflicts %+v err %v, want renamed.txt refused", conflicts, err)
	}
	if text(t, filepath.Join(folder, "a.txt")) != "one\n" || text(t, filepath.Join(folder, "doc.md")) != "d\n" ||
		text(t, filepath.Join(folder, "renamed.txt")) != "<missing>" {
		t.Fatal("an apply refused for markers wrote the folder")
	}
	resolved := putChangeset(t, c, workspace.Changeset{Space: "job_1", Checkpoint: "r", Files: []workspace.FileChange{
		{Path: "a.txt", Base: base["a.txt"]},
		{Path: "renamed.txt", Now: fileOf("OURS\nTHEIRS\n", 0o644)},
		{Path: "doc.md", Base: base["doc.md"], Now: fileOf(gits, 0o644)},
	}}, map[string]string{"r": "OURS\nTHEIRS\n", "g": gits})
	files, conflicts, _, err := j.ApplyJob(context.Background(), []workspace.Place{{Ref: ref}}, "", nil, resolved, true)
	if err != nil || len(conflicts) != 0 || len(files) != 3 {
		t.Fatalf("apply once resolved: files %v conflicts %+v err %v", files, conflicts, err)
	}
	if text(t, filepath.Join(folder, "renamed.txt")) != "OURS\nTHEIRS\n" || text(t, filepath.Join(folder, "doc.md")) != gits {
		t.Fatal("the combined file, or the doc showing git's markers, was not written")
	}
}

// A file past any read bound still applies: the marker check reads it as a
// stream (review finding, 2026-11-24: a 64 MiB bound refused a valid file).
func TestApplyLargeFileReadForMarkers(t *testing.T) {
	folder := t.TempDir()
	c, ref := newConnector(t, folder)
	big := strings.Repeat("0123456789abcdef", (65<<20)/16) + "\n"
	cs := putChangeset(t, c, workspace.Changeset{Space: "job_1", Checkpoint: "b", Files: []workspace.FileChange{
		{Path: "big.txt", Now: fileOf(big, 0o644)},
	}}, map[string]string{"b": big})
	files, conflicts, _, err := Jobs{Connector: c}.ApplyJob(context.Background(), []workspace.Place{{Ref: ref}}, "", nil, cs, true)
	if err != nil || len(conflicts) != 0 || len(files) != 1 {
		t.Fatalf("apply of a 65 MiB file: files %v conflicts %+v err %v", files, conflicts, err)
	}
}

// In a workspace with no merge pending, nothing is read for markers: a file
// that shows AgentBus's own marker lines (a guide) applies (review finding,
// 2026-11-24).
func TestApplyWithoutMergeIgnoresMarkers(t *testing.T) {
	folder := t.TempDir()
	c, ref := newConnector(t, folder)
	guide := "<<<<<<< this session\nOURS\n=======\nTHEIRS\n>>>>>>> your folder\n"
	cs := putChangeset(t, c, workspace.Changeset{Space: "job_1", Checkpoint: "g", Files: []workspace.FileChange{
		{Path: "guide.md", Now: fileOf(guide, 0o644)},
	}}, map[string]string{"g": guide})
	files, conflicts, _, err := Jobs{Connector: c}.ApplyJob(context.Background(), []workspace.Place{{Ref: ref}}, "", nil, cs, false)
	if err != nil || len(conflicts) != 0 || len(files) != 1 {
		t.Fatalf("apply of a guide with no merge pending: files %v conflicts %+v err %v", files, conflicts, err)
	}
}

// A path an update's write left as it was is refused by Apply's own check,
// as a file with a merge's markers is (review t_684236f439a9624e P1: the
// copy at such a path is not the merge's, so the difference was applied as
// the session's work: an incoming file became a removal in the person's
// folder). It is refused while the copy still holds what the update left
// there: a file with that content, or no file where it held none. A path a
// turn changed since is applied, and so is one the list does not name.
func TestApplyRefusesWhatAnUpdateLeft(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, map[string]string{"a.txt": "one\n", "cache": "the person's\n", "b.txt": "b\n", "gone.txt": "g\n"})
	c, ref := newConnector(t, folder)
	j := Jobs{Connector: c}
	places := []workspace.Place{{Ref: ref}}
	base := map[string]*workspace.File{"a.txt": fileOf("one\n", 0o644), "cache": fileOf("the person's\n", 0o644),
		"b.txt": fileOf("b\n", 0o644), "gone.txt": fileOf("g\n", 0o644)}
	const joined = "one\nfrom a command\n"
	left := []queue.LeftFile{{Path: "cache"}, {Path: "a.txt", Hash: fileOf(joined, 0o644).Hash}, {Path: "b.txt", Hash: "00"}}
	// The copy as the update left it: no file at cache, a.txt as joined,
	// and two edits of the turn's own, one of them a removal.
	asLeft := putChangeset(t, c, workspace.Changeset{Space: "job_1", Checkpoint: "l", Files: []workspace.FileChange{
		{Path: "a.txt", Base: base["a.txt"], Now: fileOf(joined, 0o644)},
		{Path: "cache", Base: base["cache"]},
		{Path: "b.txt", Base: base["b.txt"], Now: fileOf("B\n", 0o644)},
		{Path: "gone.txt", Base: base["gone.txt"]},
	}}, map[string]string{"j": joined, "b": "B\n"})
	p, err := j.PreviewJob(context.Background(), places, "", nil, asLeft, true, left...)
	if err != nil || len(p.Conflicts) != 2 || p.Conflicts[0].Path != "a.txt" || p.Conflicts[1].Path != "cache" ||
		p.Conflicts[0].Why != WhyLeft || p.Conflicts[1].Why != WhyLeft || !p.Conflicts[0].Markers {
		t.Fatalf("preview: conflicts %+v err %v, want a.txt and cache, %q", p.Conflicts, err, WhyLeft)
	}
	_, conflicts, _, err := j.ApplyJob(context.Background(), places, "", nil, asLeft, true, left...)
	if err != nil || len(conflicts) != 2 || conflicts[0].Path != "a.txt" || conflicts[1].Path != "cache" || !conflicts[1].Markers || conflicts[1].Why != WhyLeft {
		t.Fatalf("apply: conflicts %+v err %v, want a.txt and cache refused", conflicts, err)
	}
	if text(t, filepath.Join(folder, "cache")) != "the person's\n" || text(t, filepath.Join(folder, "a.txt")) != "one\n" ||
		text(t, filepath.Join(folder, "b.txt")) != "b\n" || text(t, filepath.Join(folder, "gone.txt")) != "g\n" {
		t.Fatal("an apply refused for what an update left wrote the folder")
	}
	// A turn changed both paths: the same apply writes them.
	resolved := putChangeset(t, c, workspace.Changeset{Space: "job_1", Checkpoint: "r", Files: []workspace.FileChange{
		{Path: "a.txt", Base: base["a.txt"], Now: fileOf("one\ncombined\n", 0o644)},
		{Path: "cache", Base: base["cache"], Now: fileOf("the agent's\n", 0o644)},
		{Path: "b.txt", Base: base["b.txt"], Now: fileOf("B\n", 0o644)},
		{Path: "gone.txt", Base: base["gone.txt"]},
	}}, map[string]string{"c": "one\ncombined\n", "a": "the agent's\n", "b": "B\n"})
	if _, conflicts, _, err := j.ApplyJob(context.Background(), places, "", nil, resolved, true, left...); err != nil || len(conflicts) != 0 {
		t.Fatalf("apply once the agent changed them: conflicts %+v err %v", conflicts, err)
	}
	if text(t, filepath.Join(folder, "cache")) != "the agent's\n" || text(t, filepath.Join(folder, "a.txt")) != "one\ncombined\n" ||
		text(t, filepath.Join(folder, "b.txt")) != "B\n" || text(t, filepath.Join(folder, "gone.txt")) != "<missing>" {
		t.Fatal("the resolved apply did not write the folder")
	}
}

// The person's folder may hold a folder this process cannot list, such as a
// container's data. A snapshot only reads, so it leaves that folder out and
// names it, rather than refuse every session on the folder.
func TestSnapshotLeavesOutAFolderItCannotList(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{"a.txt": "a", "pgdata/base": "b"})
	locked := filepath.Join(dir, "pgdata")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(locked, 0o755)
	if _, err := os.ReadDir(locked); err == nil {
		t.Skip("this process lists every folder")
	}
	c, ref := newConnector(t, dir)
	taken, err := c.Snapshot(context.Background(), ref)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if taken.Files != 1 || len(taken.Opaque) != 1 || taken.Opaque[0] != "pgdata" {
		t.Fatalf("snapshot of %d files, opaque %v: want a.txt alone, pgdata opaque", taken.Files, taken.Opaque)
	}
}

// An update a turn made while it ran read the folder, and an apply of an
// earlier turn then wrote into it (#211). Applying the turn from the folder as
// the update read it, with that apply's write on top (queue.Spec.ApplyOver),
// writes only what the turn adds and leaves the person's undo of the earlier
// apply alone; from the update alone it would write that file back over it.
func TestApplyGoesFromTheUpdateWithEarlierAppliesOnTop(t *testing.T) {
	folder := t.TempDir()
	// The person put a.txt and b.txt back after the apply of turn 1.
	write(t, folder, map[string]string{"a.txt": "0\n", "b.txt": "b0\n"})
	c, ref := newConnector(t, folder)
	base := map[string]*workspace.File{"a.txt": fileOf("0\n", 0o644), "b.txt": fileOf("b0\n", 0o644)}
	// The update read the folder with the person's edit to b.txt.
	read := putChangeset(t, c, workspace.Changeset{Space: "job_1", Checkpoint: "read", Files: []workspace.FileChange{
		{Path: "b.txt", Base: base["b.txt"], Now: fileOf("b1\n", 0o644)},
	}}, map[string]string{"b1": "b1\n"})
	t1 := putChangeset(t, c, workspace.Changeset{Space: "job_1", Checkpoint: "t1", Files: []workspace.FileChange{
		{Path: "a.txt", Base: base["a.txt"], Now: fileOf("ours\n", 0o644)},
	}}, map[string]string{"ours": "ours\n"})
	t2 := putChangeset(t, c, workspace.Changeset{Space: "job_1", Checkpoint: "t2", Files: []workspace.FileChange{
		{Path: "a.txt", Base: base["a.txt"], Now: fileOf("ours\n", 0o644)},
		{Path: "b.txt", Base: base["b.txt"], Now: fileOf("b1\n", 0o644)},
		{Path: "d.txt", Now: fileOf("later\n", 0o644)},
	}}, map[string]string{"d": "later\n"})
	places := []workspace.Place{{Ref: ref}}
	j := Jobs{Connector: c}

	p, err := j.PreviewJob(context.Background(), places, read, []queue.Write{{To: t1}}, t2, false)
	if err != nil || len(p.Files) != 1 || p.Files[0].Path != "d.txt" || len(p.Conflicts) != 0 {
		t.Fatalf("preview from the update with the earlier apply on top: %+v (%v), want only d.txt", p, err)
	}
	files, conflicts, _, err := j.ApplyJob(context.Background(), places, read, []queue.Write{{To: t1}}, t2, false)
	if err != nil || len(conflicts) != 0 || len(files) != 1 || files[0] != "d.txt" {
		t.Fatalf("apply: files %v conflicts %+v err %v, want only d.txt", files, conflicts, err)
	}
	if text(t, filepath.Join(folder, "a.txt")) != "0\n" || text(t, filepath.Join(folder, "b.txt")) != "b0\n" || text(t, filepath.Join(folder, "d.txt")) != "later\n" {
		t.Fatalf("the folder after: a %q b %q d %q", text(t, filepath.Join(folder, "a.txt")), text(t, filepath.Join(folder, "b.txt")), text(t, filepath.Join(folder, "d.txt")))
	}

	// Without the write on top, a.txt would be written back.
	if err := os.Remove(filepath.Join(folder, "d.txt")); err != nil {
		t.Fatal(err)
	}
	files, _, _, err = j.ApplyJob(context.Background(), places, read, nil, t2, false)
	if err != nil || len(files) != 2 || files[0] != "a.txt" {
		t.Fatalf("apply from the update alone: files %v (%v), want a.txt written back too", files, err)
	}

	// A write of a changeset that is not there refuses the apply and writes nothing.
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := j.ApplyJob(context.Background(), places, read, []queue.Write{{To: strings.Repeat("0", 64)}}, t2, false); !errors.Is(err, ErrChangeset) {
		t.Fatalf("apply with a write that is not in the store: %v, want ErrChangeset", err)
	}
}
