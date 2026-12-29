package isolation

import (
	"errors"
	"fmt"
	"github.com/staysup/agentbus/connector"
	"github.com/staysup/agentbus/workspace"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The same apply again, as after a lost answer, finds every file already
// as the turn left it and writes nothing. Once the person changed the file
// after it, it is refused, and still writes nothing: the control plane
// answers a repeated request with the apply that ran (queue.Apply).
func TestApplyAgain(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "one\n"})
	b, s := open(t, Copy, src)
	defer b.Close(s)
	fixture(t, s.Dir, map[string]string{"a.txt": "two\n"})
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	first, err := applyIn(t, s, src, Base, "t1")
	if err != nil || len(first.Files) != 1 {
		t.Fatalf("apply: %+v %v", first, err)
	}
	again, err := applyIn(t, s, src, Base, "t1")
	if err != nil || len(again.Files) != 0 {
		t.Fatalf("apply again: %+v %v", again, err)
	}
	fixture(t, src, map[string]string{"a.txt": "theirs\n"})
	var cf *connector.Conflict
	if _, err := applyIn(t, s, src, Base, "t1"); !errors.As(err, &cf) {
		t.Fatalf("apply over their change: %v", err)
	}
	if read(t, filepath.Join(src, "a.txt")) != "theirs\n" {
		t.Fatal("the third apply wrote")
	}
}

// Two sessions change the same file: one copied from a folder, one from a
// folder inside it. Applied at once, one writes and the other is refused:
// neither writes over the other.
func TestConcurrentAppliesToOneFolder(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"sub/z.txt": "start\n"})
	work := filepath.Join(t.TempDir(), "worktrees")
	b, _ := Get(Copy)
	var spaces []*Space
	for i, c := range []struct{ id, folder, file string }{
		{"job_a", src, "sub/z.txt"}, {"job_b", filepath.Join(src, "sub"), "z.txt"}} {
		s, err := b.Open(Request{ID: c.id, Workdir: work, Folder: c.folder})
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close(s)
		fixture(t, s.Dir, map[string]string{c.file: fmt.Sprintf("from %d\n", i)})
		if _, err := b.Checkpoint(s, "t1"); err != nil {
			t.Fatal(err)
		}
		spaces = append(spaces, s)
	}
	errs := make(chan error, 2)
	for _, s := range spaces {
		go func() { _, err := applyIn(t, s, src, Base, "t1"); errs <- err }()
	}
	ok, refused := 0, 0
	for range 2 {
		var cf *connector.Conflict
		switch err := <-errs; {
		case err == nil:
			ok++
		case errors.As(err, &cf):
			refused++
		default:
			t.Fatal(err)
		}
	}
	if ok != 1 || refused != 1 {
		t.Fatalf("%d applied, %d refused; want one of each", ok, refused)
	}
}

// A turn's diff gives each changed text file its own diff, the first turn's
// from the person's folder (base saves nothing), and marks a binary file.
func TestDiffHasFileDiffs(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "one\ntwo\n", "gone.txt": "bye\n", "bin": "x\x00y"})
	b, s := open(t, Copy, src)
	defer b.Close(s)
	fixture(t, s.Dir, map[string]string{"a.txt": "one\n2\n", "new.txt": "hi\n", "bin": "x\x00z"})
	os.Remove(filepath.Join(s.Dir, "gone.txt"))
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	c, err := b.Diff(s, Base, "t1")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range c.Files {
		switch {
		case f.Diff != nil:
			got[f.Path] = *f.Diff
		case f.DiffLeftOut:
			got[f.Path] = "left out"
		}
	}
	want := map[string]string{
		"a.txt":    "--- a/a.txt\n+++ b/a.txt\n@@ -1,2 +1,2 @@\n one\n-two\n+2\n",
		"new.txt":  "--- /dev/null\n+++ b/new.txt\n@@ -0,0 +1 @@\n+hi\n",
		"gone.txt": "--- a/gone.txt\n+++ /dev/null\n@@ -1 +0,0 @@\n-bye\n",
		"bin":      "left out",
	}
	for p, w := range want {
		if got[p] != w {
			t.Errorf("%s: %q, want %q", p, got[p], w)
		}
	}

	// The person's file changed since: the first diff kept the earlier
	// content it read, checked against its hash, so a later diff still
	// shows it, and never the person's new content.
	fixture(t, src, map[string]string{"a.txt": "theirs\n"})
	c, err = b.Diff(s, Base, "t1")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range c.Files {
		if f.Path == "a.txt" && (f.Diff == nil || *f.Diff != want["a.txt"]) {
			t.Fatalf("a.txt after the person changed it: %+v", f)
		}
	}
	// A Merkle copy whose earlier content was never read, once the person's
	// file changed, has it left out, never wrong. A git-backed copy keeps the
	// Base content in its own repo, so it always shows the right diff and never
	// depends on the person's folder: this lazy-base limit does not apply.
	src2 := t.TempDir()
	fixture(t, src2, map[string]string{"a.txt": "one\ntwo\n"})
	b2, s2 := open(t, Copy, src2)
	if s2.hasShadow() {
		return
	}
	fixture(t, s2.Dir, map[string]string{"a.txt": "one\n2\n"})
	b2.Checkpoint(s2, "t1")
	fixture(t, src2, map[string]string{"a.txt": "theirs\n"})
	c, err = b2.Diff(s2, Base, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Files) != 1 || c.Files[0].Diff != nil || !c.Files[0].DiffLeftOut {
		t.Fatalf("a.txt of a copy never read: %+v", c.Files)
	}
}

// The diffs of one checkpoint diff share one time limit: past it, no
// more git runs, every file left has no diff, and DiffsCut says so, so a
// git that hangs never holds the space for long. Here the limit has passed
// when the diffs start (diffsTime 0): no git runs, both files are cut.
func TestFileDiffsShareOneTimeLimit(t *testing.T) {
	dir := t.TempDir()
	ran := filepath.Join(dir, "ran")
	shim := filepath.Join(dir, "git")
	if err := os.WriteFile(shim, []byte("#!/bin/sh\necho x >> "+ran+"\nexit 2\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Only the diffs' git: the copy's own private repo runs the real one.
	workspace.UseDiffGit(shim, nil)
	t.Cleanup(func() { workspace.UseDiffGit(realGit(t), nil) })
	old := diffsTime
	diffsTime = 0
	t.Cleanup(func() { diffsTime = old })

	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "one\n", "b.txt": "two\n"})
	b, s := open(t, Copy, src)
	defer b.Close(s)
	fixture(t, s.Dir, map[string]string{"a.txt": "ONE\n", "b.txt": "TWO\n"})
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	c, err := b.Diff(s, Base, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if !c.DiffsCut || len(c.Files) != 2 {
		t.Fatalf("diffs past the time limit: %+v", c)
	}
	for _, f := range c.Files {
		if f.Diff != nil || !f.DiffLeftOut {
			t.Fatalf("%s: %+v, want left out", f.Path, f)
		}
	}
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("git ran past the time limit")
	}
}

// realGit is the git on PATH, which the diffs ran before a test pointed
// them elsewhere.
func realGit(t *testing.T) string {
	p, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	return p
}
