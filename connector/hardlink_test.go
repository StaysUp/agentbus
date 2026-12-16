package connector

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/staysup/agentbus/workspace"
)

// linkedFolder is a folder whose a.txt and b.txt are two names of one file,
// holding "ordinary text\n" at 0644.
func linkedFolder(t *testing.T) string {
	t.Helper()
	folder := t.TempDir()
	a := filepath.Join(folder, "a.txt")
	if err := os.WriteFile(a, []byte("ordinary text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(a, 0o644); err != nil { // the umask may have narrowed it
		t.Fatal(err)
	}
	if err := os.Link(a, filepath.Join(folder, "b.txt")); err != nil {
		t.Fatal(err)
	}
	return folder
}

// An apply changes no path it did not list (#215). A change to a.txt, a
// name its file shares with b.txt in the person's folder, puts a new file at
// a.txt and leaves b.txt the file it was, bytes and mode, whether the change
// is to the mode only or to the content.
func TestApplyLeavesTheOtherNamesOfAFile(t *testing.T) {
	for _, tc := range []struct {
		name    string
		now     *workspace.File
		content string
	}{
		{"mode only", fileOf("ordinary text\n", 0o755), "ordinary text\n"},
		{"content", fileOf("new text\n", 0o644), "new text\n"},
		{"content and mode", fileOf("new text\n", 0o755), "new text\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			folder := linkedFolder(t)
			c, ref := newConnector(t, folder)
			h := putChangeset(t, c, workspace.Changeset{Space: "job_1", Checkpoint: "t1", Files: []workspace.FileChange{
				{Path: "a.txt", Base: fileOf("ordinary text\n", 0o644), Now: tc.now},
			}}, map[string]string{"a": tc.content})
			p, err := c.Preview(context.Background(), ref, "", h)
			if err != nil || len(p.Conflicts) != 0 || len(p.Files) != 1 || p.Files[0].Path != "a.txt" {
				t.Fatalf("preview: %+v %v", p, err)
			}
			got, err := c.Apply(context.Background(), ref, "", h)
			if err != nil || !reflect.DeepEqual(got.Files, []string{"a.txt"}) {
				t.Fatalf("apply: %+v %v", got, err)
			}
			a, _ := os.Lstat(filepath.Join(folder, "a.txt"))
			b, _ := os.Lstat(filepath.Join(folder, "b.txt"))
			if a.Mode().Perm() != tc.now.Mode.Perm() || text(t, filepath.Join(folder, "a.txt")) != tc.content {
				t.Errorf("a.txt is %04o %q, want %04o %q", a.Mode().Perm(), text(t, filepath.Join(folder, "a.txt")), tc.now.Mode.Perm(), tc.content)
			}
			if b.Mode().Perm() != 0o644 || text(t, filepath.Join(folder, "b.txt")) != "ordinary text\n" {
				t.Errorf("the apply changed b.txt, which it did not list: %04o %q", b.Mode().Perm(), text(t, filepath.Join(folder, "b.txt")))
			}
			// The folder is now as the changes leave it: a fresh preview has
			// nothing left to do.
			if again, err := c.Preview(context.Background(), ref, "", h); err != nil || len(again.Files) != 0 {
				t.Fatalf("preview after the apply: %+v %v", again, err)
			}
		})
	}
}

// A new mode that allows no read still lands, at a.txt only: the file put
// there is checked as it is copied, never read back.
func TestApplyModeWithNoRead(t *testing.T) {
	folder := linkedFolder(t)
	c, ref := newConnector(t, folder)
	h := putChangeset(t, c, workspace.Changeset{Space: "job_1", Checkpoint: "t1", Files: []workspace.FileChange{
		{Path: "a.txt", Base: fileOf("ordinary text\n", 0o644), Now: fileOf("ordinary text\n", 0)},
	}}, map[string]string{"a": "ordinary text\n"})
	got, err := c.Apply(context.Background(), ref, "", h)
	if err != nil || !reflect.DeepEqual(got.Files, []string{"a.txt"}) {
		t.Fatalf("apply: %+v %v", got, err)
	}
	a, _ := os.Lstat(filepath.Join(folder, "a.txt"))
	defer os.Chmod(filepath.Join(folder, "a.txt"), 0o644) // so the folder can go
	b, _ := os.Lstat(filepath.Join(folder, "b.txt"))
	if a.Mode().Perm() != 0 || b.Mode().Perm() != 0o644 || text(t, filepath.Join(folder, "b.txt")) != "ordinary text\n" {
		t.Fatalf("a.txt %04o, b.txt %04o: want 0000 and b.txt untouched", a.Mode().Perm(), b.Mode().Perm())
	}
}

// A mode-only change replaces the file at its name, and the file put there
// is read from the folder: a file edited after the check but before the
// apply puts anything in place refuses it, and nothing is written.
func TestApplyModeOnlyEditedMeanwhile(t *testing.T) {
	folder := t.TempDir()
	write(t, folder, map[string]string{"s.sh": "x\n"})
	os.Chmod(filepath.Join(folder, "s.sh"), 0o644)
	c, ref := newConnector(t, folder)
	h := putChangeset(t, c, workspace.Changeset{Space: "job_1", Checkpoint: "t1", Files: []workspace.FileChange{
		{Path: "s.sh", Base: fileOf("x\n", 0o644), Now: fileOf("x\n", 0o755)},
	}}, map[string]string{"s": "x\n"})
	lookAgain = func(string) { write(t, folder, map[string]string{"s.sh": "mine\n"}) }
	defer func() { lookAgain = nil }()
	if _, err := c.Apply(context.Background(), ref, "", h); err == nil {
		t.Fatal("an apply over a file edited meanwhile was not refused")
	}
	fi, _ := os.Lstat(filepath.Join(folder, "s.sh"))
	if text(t, filepath.Join(folder, "s.sh")) != "mine\n" || fi.Mode().Perm() != 0o644 {
		t.Fatalf("a refused apply wrote: %04o %q", fi.Mode().Perm(), text(t, filepath.Join(folder, "s.sh")))
	}
}

// The preview names a mode change, the folder's mode now and the one the
// apply leaves (#214): chmod 0755 and chmod 0600 of the same bytes are two
// previews, and each says which. A file whose mode stays names none.
func TestPreviewNamesTheModeChange(t *testing.T) {
	for _, want := range []os.FileMode{0o755, 0o600} {
		folder := t.TempDir()
		write(t, folder, map[string]string{"run.sh": "echo hi\n", "same.txt": "a\n", "tool": "x\x00y"})
		for _, n := range []string{"run.sh", "same.txt", "tool"} {
			os.Chmod(filepath.Join(folder, n), 0o644)
		}
		c, ref := newConnector(t, folder)
		h := putChangeset(t, c, workspace.Changeset{Space: "job_1", Checkpoint: "t1", Files: []workspace.FileChange{
			{Path: "run.sh", Base: fileOf("echo hi\n", 0o644), Now: fileOf("echo hi\n", want)},
			{Path: "same.txt", Base: fileOf("a\n", 0o644), Now: fileOf("b\n", 0o644)},
			{Path: "tool", Base: fileOf("x\x00y", 0o644), Now: fileOf("x\x00y", want)},
		}}, map[string]string{"r": "echo hi\n", "s": "b\n", "t": "x\x00y"})
		p, err := c.Preview(context.Background(), ref, "", h)
		if err != nil || len(p.Files) != 3 {
			t.Fatalf("preview: %+v %v", p, err)
		}
		run, same, tool := p.Files[0], p.Files[1], p.Files[2]
		if run.Path != "run.sh" || run.Change != "modified" || run.OldMode != "0644" || run.NewMode != fmt.Sprintf("%04o", want) {
			t.Errorf("chmod %04o: preview %+v, want old_mode 0644, new_mode %04o", want, run, want)
		}
		// A binary file whose bytes stay has no diff to leave out.
		if tool.Path != "tool" || tool.DiffLeftOut || tool.Diff != nil || tool.NewMode != fmt.Sprintf("%04o", want) {
			t.Errorf("chmod %04o of a binary file: preview %+v, want its modes and no diff left out", want, tool)
		}
		if same.OldMode != "" || same.NewMode != "" {
			t.Errorf("a file whose mode stays names a mode change: %+v", same)
		}
		if _, err := c.Apply(context.Background(), ref, "", h); err != nil {
			t.Fatal(err)
		}
		if fi, _ := os.Lstat(filepath.Join(folder, "run.sh")); fi.Mode().Perm() != want {
			t.Errorf("apply left %04o, the preview said %s", fi.Mode().Perm(), run.NewMode)
		}
	}
}
