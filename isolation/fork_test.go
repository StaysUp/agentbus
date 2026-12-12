package isolation

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A copy made from another copy at a checkpoint holds the checkpoint's files,
// not the source's live ones; keeps the source's ignored folders; starts with
// one checkpoint, its Base, with nothing changed; records its own turns; and
// leaves the source exactly as it was.
func TestForkHoldsTheCheckpoint(t *testing.T) {
	folder := t.TempDir()
	fixture(t, folder, map[string]string{"a.txt": "a0", "keep.txt": "k", ".gitignore": "cache/\n"})
	b, src := open(t, Copy, folder)
	// Turn t1 edits a.txt and adds b.txt; a build fills an ignored folder.
	fixture(t, src.Dir, map[string]string{"a.txt": "a1", "b.txt": "b1", "cache/obj": "o1", "node_modules/m/index.js": "m"})
	if _, err := b.Checkpoint(src, "t1"); err != nil {
		t.Fatal(err)
	}
	// The source's turn goes on after the checkpoint: these must not reach the fork.
	fixture(t, src.Dir, map[string]string{"a.txt": "a2", "late.txt": "late"})
	if err := os.Remove(filepath.Join(src.Dir, "keep.txt")); err != nil {
		t.Fatal(err)
	}

	fork, err := b.Open(Request{ID: "job_2", Workdir: src.Workdir, From: src, FromCheckpoint: "t1"})
	if err != nil {
		t.Fatalf("fork: %v", err)
	}
	t.Cleanup(func() { b.Close(fork) })

	for p, want := range map[string]string{"a.txt": "a1", "b.txt": "b1", "keep.txt": "k", "late.txt": "<missing>",
		"cache/obj": "o1", "node_modules/m/index.js": "m"} {
		if got := read(t, filepath.Join(fork.Dir, p)); got != want {
			t.Errorf("fork %s = %q, want %q", p, got, want)
		}
	}
	if got := names(t, b, fork); len(got) != 1 || got[0] != Base {
		t.Fatalf("fork checkpoints = %v, want only %s", got, Base)
	}
	if fork.From != src.ID || fork.FromCheckpoint != "t1" || fork.Ref != src.Ref {
		t.Fatalf("fork record = from %q at %q, ref %q", fork.From, fork.FromCheckpoint, fork.Ref)
	}
	// Nothing changed yet: the fork's first turn starts from a clean Base.
	if _, err := b.Checkpoint(fork, "f1"); err != nil {
		t.Fatal(err)
	}
	if c, err := b.Diff(fork, Base, Base); err != nil || len(c.Files) != 0 {
		t.Fatalf("an unchanged fork has changes %v (%v)", c.Files, err)
	}
	// The fork's own turn is its own: its diff is against the checkpoint.
	fixture(t, fork.Dir, map[string]string{"b.txt": "fork"})
	if _, err := b.Checkpoint(fork, "f2"); err != nil {
		t.Fatal(err)
	}
	c, err := b.Diff(fork, Base, "f2")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Files) != 1 || c.Files[0].Path != "b.txt" {
		t.Fatalf("fork diff = %v, want b.txt only", c.Files)
	}
	// The source is untouched: its live files and its checkpoints.
	for p, want := range map[string]string{"a.txt": "a2", "b.txt": "b1", "late.txt": "late", "keep.txt": "<missing>"} {
		if got := read(t, filepath.Join(src.Dir, p)); got != want {
			t.Errorf("source %s = %q, want %q", p, got, want)
		}
	}
	if got := names(t, b, src); len(got) != 2 || got[1] != "t1" {
		t.Fatalf("source checkpoints = %v", got)
	}
	// A retry of the job that made the fork finds it as it is.
	again, err := b.Open(Request{ID: "job_2", Workdir: src.Workdir, From: src, FromCheckpoint: "t1"})
	if err != nil || read(t, filepath.Join(again.Dir, "b.txt")) != "fork" {
		t.Fatalf("a retry made the fork again (%v)", err)
	}
	// It loads like any copy, and closing it leaves the source alone.
	if _, err := LoadID(src.Workdir, "job_2"); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(fork); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(src.Dir, "a.txt")) != "a2" {
		t.Fatal("closing the fork changed the source")
	}
}

// A fork of the source's Base holds the folder as the source was made.
func TestForkOfBase(t *testing.T) {
	folder := t.TempDir()
	fixture(t, folder, map[string]string{"a.txt": "a0"})
	b, src := open(t, Copy, folder)
	fixture(t, src.Dir, map[string]string{"a.txt": "a1"})
	fork, err := b.Open(Request{ID: "job_2", Workdir: src.Workdir, From: src, FromCheckpoint: Base})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close(fork) })
	if got := read(t, filepath.Join(fork.Dir, "a.txt")); got != "a0" {
		t.Fatalf("fork of base a.txt = %q", got)
	}
}

// A checkpoint the source does not hold, a bad name, the source itself, and a
// source with no private git are refused in words, and leave nothing behind.
func TestForkRefusals(t *testing.T) {
	folder := t.TempDir()
	fixture(t, folder, map[string]string{"a.txt": "a0"})
	b, src := open(t, Copy, folder)
	noGit := *src
	noGit.Shadow = false
	cases := map[string]Request{
		"missing":    {ID: "job_2", From: src, FromCheckpoint: "t_nope"},
		"bad name":   {ID: "job_2", From: src, FromCheckpoint: "../x"},
		"itself":     {ID: src.ID, From: src, FromCheckpoint: Base},
		"no history": {ID: "job_2", From: &noGit, FromCheckpoint: Base},
		"no source":  {ID: "job_2", From: &Space{}, FromCheckpoint: Base},
	}
	for name, r := range cases {
		r.Workdir = src.Workdir
		_, err := b.Open(r)
		var rf *Refusal
		if !errors.As(err, &rf) {
			t.Errorf("%s: err = %v, want a refusal", name, err)
		}
		if r.ID != src.ID {
			if _, err := LoadID(src.Workdir, r.ID); err == nil {
				t.Errorf("%s: a refused fork left a copy", name)
			}
			if exists(filepath.Join(src.Workdir, r.ID)) {
				t.Errorf("%s: a refused fork left files", name)
			}
		}
	}
}

// A copy with no private git (here one built from a snapshot; an overlay on
// Linux is the same) is forked as it is when the fork is made, ignored
// folders included, with no link to the person's repo; a checkpoint it does
// not hold is refused.
func TestForkOfACopyWithNoHistory(t *testing.T) {
	repo := t.TempDir()
	fixture(t, repo, map[string]string{"a.txt": "a0", ".gitignore": "cache/\n"})
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "c"}} {
		if out, err := gitCmd(append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	b, src := openFromSnapshot(t, repo)
	if src.hasShadow() {
		t.Fatal("a copy built from a snapshot keeps a private git")
	}
	fixture(t, src.Dir, map[string]string{"a.txt": "a1", "cache/obj": "o"})
	if _, err := b.Checkpoint(src, "t1"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Open(Request{ID: "job_3", Workdir: src.Workdir, From: src, FromCheckpoint: "t_nope"}); err == nil {
		t.Fatal("a checkpoint the source does not hold was not refused")
	}
	cb, _ := Get(Copy)
	fork, err := cb.Open(Request{ID: "job_2", Workdir: src.Workdir, From: src, FromCheckpoint: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cb.Close(fork) })
	if read(t, filepath.Join(fork.Dir, "a.txt")) != "a1" || read(t, filepath.Join(fork.Dir, "cache/obj")) != "o" {
		t.Fatal("the fork does not hold the source's files")
	}
	if fi, err := os.Lstat(filepath.Join(fork.Dir, ".git")); err == nil && !fi.IsDir() {
		t.Fatal("the fork kept the worktree's link to the person's repo")
	}
	fixture(t, fork.Dir, map[string]string{"b.txt": "b"})
	if _, err := cb.Checkpoint(fork, "f1"); err != nil {
		t.Fatal(err)
	}
	if c, err := cb.Diff(fork, Base, "f1"); err != nil || len(c.Files) != 1 || c.Files[0].Path != "b.txt" {
		t.Fatalf("fork diff %v (%v), want b.txt", c.Files, err)
	}
}

// A source with no private git, frozen at a call (Freeze) and changed after
// it: the fork made from that checkpoint holds the files as they were at the
// call, ignored folders included, never the live copy later (review P1,
// 2026-11-28: forked live, a command saw edits made after its call). So does
// a second fork from the same checkpoint (review P2, 2026-11-28: the first
// fork removed the frozen files, and the second read the live ones). The
// frozen files go when the source is closed.
func forkFrozenAtTheCall(t *testing.T, src *Space) {
	t.Helper()
	fixture(t, src.Dir, map[string]string{"a.txt": "at the call", "cache/obj": "o1"})
	name, err := Freeze(src, "cp_1")
	if err != nil || name != "cp_1" {
		t.Fatalf("Freeze: %q %v", name, err)
	}
	if again, err := Freeze(src, "cp_1"); err != nil || again != name {
		t.Fatalf("Freeze again: %q %v", again, err)
	}
	fixture(t, src.Dir, map[string]string{"a.txt": "after the call", "cache/obj": "o2", "late.txt": "l"})
	cb, _ := Get(Copy)
	fork, err := cb.Open(Request{ID: "job_2", Workdir: src.Workdir, From: src, FromCheckpoint: name})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cb.Close(fork) })
	if got := read(t, filepath.Join(fork.Dir, "a.txt")); got != "at the call" {
		t.Fatalf("the fork holds a.txt %q, want it as it was at the call", got)
	}
	if got := read(t, filepath.Join(fork.Dir, "cache/obj")); got != "o1" {
		t.Fatalf("the fork holds cache/obj %q, want it as it was at the call", got)
	}
	if _, err := os.Lstat(filepath.Join(fork.Dir, "late.txt")); err == nil {
		t.Fatal("the fork holds a file made after the call")
	}
	fixture(t, src.Dir, map[string]string{"a.txt": "later still"})
	second, err := cb.Open(Request{ID: "job_3", Workdir: src.Workdir, From: src, FromCheckpoint: name})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cb.Close(second) })
	if got := read(t, filepath.Join(second.Dir, "a.txt")); got != "at the call" {
		t.Fatalf("a second fork holds a.txt %q, want it as it was at the call", got)
	}
	if _, err := os.Lstat(filepath.Join(second.Dir, "late.txt")); err == nil {
		t.Fatal("a second fork holds a file made after the call")
	}
	frozen := src.frozenDir(name)
	sb, _ := Get(src.Backend)
	if err := sb.Close(src); err != nil {
		t.Fatal(err)
	}
	if exists(frozen) {
		t.Fatal("the frozen files stayed once the source was closed")
	}
}

// A copy built from a snapshot keeps no private git: frozen at the call.
func TestForkOfASnapshotCopyIsFrozenAtTheCall(t *testing.T) {
	repo := t.TempDir()
	fixture(t, repo, map[string]string{"a.txt": "a0", ".gitignore": "cache/\n"})
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "c"}} {
		if out, err := gitCmd(append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	_, src := openFromSnapshot(t, repo)
	if src.hasShadow() {
		t.Fatal("a copy built from a snapshot keeps a private git")
	}
	forkFrozenAtTheCall(t, src)
}

// A fork's top .git is a repo of its own, as a copy of a folder gets: what the
// source's turns left in theirs (a remote with a token, a hook, a stash, a
// reflog) is not carried, whatever the clone took (review 2026-12-09).
func TestForkLeavesOutTheSourcesGitState(t *testing.T) {
	folder := t.TempDir()
	fixture(t, folder, map[string]string{"a.txt": "a0"})
	gitInit(t, folder)
	b, src := open(t, Copy, folder)
	// The source's turns: a remote naming a token, a hook, a stashed secret.
	gitDo(t, src.Dir, "remote", "add", "leak", "https://user:sekret-token@example.invalid/r.git")
	fixture(t, src.Dir, map[string]string{".git/hooks/post-checkout": "#!/bin/sh\nexit 0\n", "a.txt": "stashed-secret"})
	gitDo(t, src.Dir, "-c", "user.name=t", "-c", "user.email=t@t", "stash")
	fixture(t, src.Dir, map[string]string{"a.txt": "a1"})
	if _, err := b.Checkpoint(src, "t1"); err != nil {
		t.Fatal(err)
	}
	fork, err := b.Open(Request{ID: "job_2", Workdir: src.Workdir, From: src, FromCheckpoint: "t1"})
	if err != nil {
		t.Fatalf("fork: %v", err)
	}
	t.Cleanup(func() { b.Close(fork) })
	if got := read(t, filepath.Join(fork.Dir, "a.txt")); got != "a1" {
		t.Fatalf("fork a.txt = %q", got)
	}
	noPathOut(t, fork.Dir, src.Dir, folder, "sekret-token")
	if out := copyGit(t, fork.Dir, "stash", "list"); strings.TrimSpace(out) != "" {
		t.Errorf("the fork holds the source's stash: %q", out)
	}
	// The new repo writes its own first reflog entries; none of the source's
	// history (its stash, the commit before it) is there.
	filepath.WalkDir(filepath.Join(fork.Dir, ".git", "logs"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), "WIP") || strings.Contains(p, "stash") {
				t.Errorf("the fork holds the source's reflog %s: %s", p, b)
			}
		}
		return nil
	})
}
