//go:build integration

package connector

import (
	"context"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/staysup/agentbus/workspace"
)

// The preview is the apply's dry run: it writes nothing, it lists the files
// the apply then writes, and each diff is the one from the folder before
// the apply to the folder after it.
func TestPreviewIsTheApply(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, map[string]string{"a.txt": "one\ntwo\n", "b.txt": "b\n", "same.txt": "s\n", "bin": "x\x00y"})
	c, ref := newConnector(t, folder)
	cs := workspace.Changeset{Space: "job_1", Checkpoint: "t1", Files: []workspace.FileChange{
		{Path: "a.txt", Base: fileOf("one\ntwo\n", 0o644), Now: fileOf("one\nTWO\nthree\n", 0o644)},
		{Path: "b.txt", Base: fileOf("b\n", 0o644)},
		{Path: "bin", Base: fileOf("x\x00y", 0o644), Now: fileOf("x\x00z", 0o644)},
		{Path: "new/n.txt", Now: fileOf("n\n", 0o644)},
		// The person already made same.txt as the turn left it: no write.
		{Path: "same.txt", Base: fileOf("old\n", 0o644), Now: fileOf("s\n", 0o644)},
	}}
	h := putChangeset(t, c, cs, map[string]string{"a": "one\nTWO\nthree\n", "bin": "x\x00z", "n": "n\n", "s": "s\n"})
	before := folderBytes(t, folder)
	p, err := c.Preview(context.Background(), ref, "", h)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(folderBytes(t, folder), before) {
		t.Fatal("the preview wrote in the folder")
	}
	if len(p.Conflicts) != 0 || p.Count != 4 {
		t.Fatalf("preview: %+v", p)
	}
	got, err := c.Apply(context.Background(), ref, "", h)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range p.Files {
		paths = append(paths, f.Path)
	}
	if !reflect.DeepEqual(paths, got.Files) {
		t.Fatalf("preview files %v, apply wrote %v", paths, got.Files)
	}
	after := folderBytes(t, folder)
	strip := func(s string) []byte {
		if s == "" {
			return nil
		}
		return []byte(s[strings.IndexByte(s, ':')+1:])
	}
	want := map[string]string{"a.txt": "modified +2 -1", "b.txt": "deleted +0 -1", "bin": "modified left out", "new/n.txt": "added +1 -0"}
	for _, f := range p.Files {
		rel := filepath.FromSlash(f.Path)
		desc := f.Change + " left out"
		if f.Diff != nil {
			desc = f.Change + " +" + strconv.Itoa(f.Added) + " -" + strconv.Itoa(f.Removed)
			if d, _, _, _ := workspace.UnifiedCount(context.Background(), f.Path, strip(before[rel]), strip(after[rel]), f.Change); d != *f.Diff {
				t.Errorf("%s: preview diff %q, the apply's change %q", f.Path, *f.Diff, d)
			}
		} else if !f.DiffLeftOut {
			t.Errorf("%s: no diff and not left out", f.Path)
		}
		if desc != want[f.Path] {
			t.Errorf("%s: %s, want %s", f.Path, desc, want[f.Path])
		}
	}
}
