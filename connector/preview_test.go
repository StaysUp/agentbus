package connector

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/staysup/agentbus/workspace"
)

// folderBytes is every file of dir, by its path, with its mode.
func folderBytes(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		fi, _ := d.Info()
		b, _ := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		out[rel] = fi.Mode().String() + ":" + string(b)
		return nil
	})
	return out
}

// A conflict is in the preview as the apply then refuses it, and the file is
// listed with its diff against the person's edit.
func TestPreviewConflictIsTheApplysRefusal(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, map[string]string{"a.txt": "one\n", "b.txt": "b\n"})
	c, ref := newConnector(t, folder)
	cs := workspace.Changeset{Space: "job_1", Checkpoint: "t1", Files: []workspace.FileChange{
		{Path: "a.txt", Base: fileOf("one\n", 0o644), Now: fileOf("A\n", 0o644)},
		{Path: "b.txt", Base: fileOf("b\n", 0o644), Now: fileOf("B\n", 0o644)},
	}}
	h := putChangeset(t, c, cs, map[string]string{"a": "A\n", "b": "B\n"})
	write(t, folder, map[string]string{"b.txt": "mine\n"})
	before := folderBytes(t, folder)
	p, err := c.Preview(context.Background(), ref, "", h)
	if err != nil || len(p.Conflicts) != 1 || p.Conflicts[0].Path != "b.txt" || p.Conflicts[0].Why != WhyChanged || p.Count != 2 {
		t.Fatalf("preview: %+v %v", p, err)
	}
	if b := p.Files[1]; b.Path != "b.txt" || b.Diff == nil || *b.Diff != "--- a/b.txt\n+++ b/b.txt\n@@ -1 +1 @@\n-mine\n+B\n" {
		t.Fatalf("conflicting file: %+v", b)
	}
	if !reflect.DeepEqual(folderBytes(t, folder), before) {
		t.Fatal("the preview wrote in the folder")
	}
	_, err = c.Apply(context.Background(), ref, "", h)
	cf, ok := err.(*Conflict)
	if !ok || len(cf.Files) != 1 || cf.Files[0].Path != p.Conflicts[0].Path || cf.Files[0].Why != p.Conflicts[0].Why {
		t.Fatalf("apply: %v, preview %+v", err, p.Conflicts)
	}
}

// With no git to make diffs with (a build without the tools bundle, no git
// on PATH), the preview still lists every file, each with no diff and no
// line counts, and says why in fixed words: never a count of its own.
func TestPreviewWithoutGit(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	folder := t.TempDir()
	write(t, folder, map[string]string{"a.txt": "one\ntwo\n"})
	c, ref := newConnector(t, folder)
	cs := workspace.Changeset{Space: "job_1", Checkpoint: "t1", Files: []workspace.FileChange{
		{Path: "a.txt", Base: fileOf("one\ntwo\n", 0o644), Now: fileOf("one\nTWO\n", 0o644)},
	}}
	h := putChangeset(t, c, cs, map[string]string{"a": "one\nTWO\n"})
	p, err := c.Preview(context.Background(), ref, "", h)
	if err != nil {
		t.Fatal(err)
	}
	if p.DiffsWhy != workspace.DiffsNoGit || len(p.Files) != 1 {
		t.Fatalf("preview without git: %+v", p)
	}
	if f := p.Files[0]; f.Diff != nil || f.Added != 0 || f.Removed != 0 || !f.DiffLeftOut {
		t.Fatalf("a file without git: %+v", f)
	}
}
