package isolation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/blobs"
	"github.com/staysup/agentbus/workspace"
)

// Fable review round 2, P1 (2026-12-02): a git worktree made inside the
// person's folder (.worktrees/x) kept its .git file in every copy, so a
// commit in it inside the copy moved the person's branch. The copy holds no
// .git below its top: a commit there changes nothing of the person's repo.
func TestCopyNestedWorktreeLeavesThePersonsRepo(t *testing.T) { nestedWorktreeLeavesRepo(t, Copy) }

func nestedWorktreeLeavesRepo(t *testing.T, backend string) {
	main := t.TempDir()
	commitIn(t, main, map[string]string{"a.txt": "a\n", ".gitignore": ".worktrees/\n"})
	gitDo(t, main, "worktree", "add", "-q", "-b", "side", filepath.Join(main, ".worktrees", "x"))
	headBefore := copyGit(t, main, "rev-parse", "side")
	before := stateUnder(t, filepath.Join(main, ".git"))
	wtGit := read(t, filepath.Join(main, ".worktrees", "x", ".git"))

	b, s := open(t, backend, main)
	wt := filepath.Join(s.Dir, ".worktrees", "x")
	if exists(filepath.Join(wt, ".git")) {
		t.Error("the copy's nested worktree keeps a .git")
	}
	fixture(t, wt, map[string]string{"turn.txt": "turn\n"})
	fixture(t, s.Dir, map[string]string{"a.txt": "a turn\n"})
	// Whatever repo git finds from there (the copy's own top, or none), a
	// commit must not reach the person's.
	gitTry(wt, "add", "-A")
	gitTry(wt, "commit", "-qm", "the turn's")
	if got := copyGit(t, main, "rev-parse", "side"); got != headBefore {
		t.Fatalf("the person's branch moved: %s, was %s", got, headBefore)
	}
	sameTree(t, "the person's repo", filepath.Join(main, ".git"), before)

	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	noDotGitIn(t, changesetNames(t, s, "t1"))
	if _, err := applyIn(t, s, main, Base, "t1"); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(main, "a.txt")) != "a turn\n" {
		t.Fatal("the turn's file did not reach the folder")
	}
	if read(t, filepath.Join(main, ".worktrees", "x", ".git")) != wtGit {
		t.Fatal("Apply changed the worktree's .git file")
	}
	sameTree(t, "the person's repo", filepath.Join(main, ".git"), before)
}

// Fable review round 3, P1 (2026-12-02): on the overlay a .git below the top
// was recorded as the work, so a turn's git init in a subfolder, or an edit
// to a nested repo's hooks, reached the person's folder through Apply. On
// every backend neither reaches the changeset or the folder; the turn's
// files beside them do.
func TestCopyTurnGitBelowTheTopStaysOut(t *testing.T) { turnGitStaysOut(t, Copy) }

func turnGitStaysOut(t *testing.T, backend string) {
	folder := t.TempDir()
	commitIn(t, folder, map[string]string{"top.txt": "top\n"})
	lib := filepath.Join(folder, "lib")
	commitIn(t, lib, map[string]string{"lib.go": "package lib\n"})
	fixture(t, lib, map[string]string{".git/hooks/pre-commit": "#!/bin/sh\nexit 0\n"})
	libBefore := stateUnder(t, filepath.Join(lib, ".git"))

	b, s := open(t, backend, folder)
	if exists(filepath.Join(s.Dir, "lib", ".git")) {
		t.Error("the copy's nested repo keeps its .git")
	}
	// The turn: a hook in the nested repo, a new repo in a subfolder, and
	// ordinary files beside each.
	fixture(t, filepath.Join(s.Dir, "lib"), map[string]string{
		".git/hooks/pre-commit": "#!/bin/sh\necho changed\n",
		".git/config":           "[core]\n\thooksPath = /tmp\n",
		"lib.go":                "package lib // turn\n",
	})
	fixture(t, filepath.Join(s.Dir, "fresh"), map[string]string{"f.txt": "f\n"})
	gitDo(t, filepath.Join(s.Dir, "fresh"), "init", "-q")
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	names := changesetNames(t, s, "t1")
	noDotGitIn(t, names)
	for _, want := range []string{"lib/lib.go", "fresh/f.txt"} {
		found := false
		for _, n := range names {
			found = found || n == want
		}
		if !found {
			t.Errorf("the changeset lacks %s: %v", want, names)
		}
	}
	if _, err := applyIn(t, s, folder, Base, "t1"); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(folder, "lib", "lib.go")) != "package lib // turn\n" ||
		read(t, filepath.Join(folder, "fresh", "f.txt")) != "f\n" {
		t.Fatal("the turn's files did not reach the folder")
	}
	sameTree(t, "the nested repo's .git", filepath.Join(lib, ".git"), libBefore)
	if exists(filepath.Join(folder, "fresh", ".git")) {
		t.Fatal("the turn's git init reached the folder")
	}
}

// A fork holds no .git below its top either: one a turn of the source made
// stays in the source.
func TestForkLeavesOutGitBelowTheTop(t *testing.T) {
	folder := t.TempDir()
	commitIn(t, folder, map[string]string{"top.txt": "top\n"})
	b, s := open(t, Copy, folder)
	fixture(t, filepath.Join(s.Dir, "fresh"), map[string]string{"f.txt": "f\n"})
	gitDo(t, filepath.Join(s.Dir, "fresh"), "init", "-q")
	c, err := b.Checkpoint(s, "t1")
	if err != nil {
		t.Fatal(err)
	}
	f, err := b.Open(Request{ID: "fork-nested", Workdir: s.Workdir, From: s, FromCheckpoint: c.Name})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close(f) })
	if exists(filepath.Join(f.Dir, "fresh", ".git")) {
		t.Fatal("the fork holds the source's nested .git")
	}
	if read(t, filepath.Join(f.Dir, "fresh", "f.txt")) != "f\n" {
		t.Fatal("the fork lacks the source's file")
	}
}

// A nested repo the parent ignores is still the work in the copy, as it is in
// the person's folder, and its own rules still leave out what they leave out:
// its rules are kept though its .git is not.
func TestNestedRepoRulesKeptWithoutItsGit(t *testing.T) {
	folder := t.TempDir()
	commitIn(t, folder, map[string]string{"top.txt": "top\n", ".gitignore": "vendor/\n"})
	lib := filepath.Join(folder, "vendor")
	commitIn(t, lib, map[string]string{"lib.go": "package lib\n", ".gitignore": "*.o\n"})
	fixture(t, lib, map[string]string{"x.o": "o\n"})
	b, s := open(t, Copy, folder)
	if exists(filepath.Join(s.Dir, "vendor", ".git")) {
		t.Fatal("the copy holds vendor/.git")
	}
	fixture(t, filepath.Join(s.Dir, "vendor"), map[string]string{"lib.go": "package lib // turn\n", "y.o": "o\n"})
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	names := strings.Join(changesetNames(t, s, "t1"), ",")
	if names != "vendor/lib.go" {
		t.Fatalf("changeset: %s, want vendor/lib.go", names)
	}
}

// noDotGitIn fails t when any path names a .git at any depth.
func noDotGitIn(t *testing.T, paths []string) {
	t.Helper()
	for _, p := range paths {
		for _, part := range strings.Split(p, "/") {
			if isDotGit(part) {
				t.Fatalf("the changeset holds %s", p)
			}
		}
	}
}

// gitTry runs git in dir and ignores how it ends: a turn's git may find no
// repo, or one with nothing to commit.
func gitTry(dir string, args ...string) {
	base := []string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgSign=false"}
	cmd := exec.Command("git", append(base, args...)...)
	// Only the fixture's repo: none named by the environment.
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); k != "GIT_DIR" && k != "GIT_WORK_TREE" && k != "GIT_INDEX_FILE" && k != "GIT_COMMON_DIR" {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	_ = cmd.Run()
}

// oldCopy is a copy of a repo with a worktree made inside it, as a copy made
// before 0.6.11 holds it: the worktree's .git file naming the person's repo,
// a nested repo of the copy's own, one whose .git links the person's objects
// (git-new-workdir), and a record with no NoGitBelow. It answers the repo,
// the worktree's branch head and the copy.
func oldCopy(t *testing.T) (string, string, *Space) {
	t.Helper()
	main := t.TempDir()
	commitIn(t, main, map[string]string{"a.txt": "a\n", ".gitignore": ".worktrees/\n"})
	gitDo(t, main, "remote", "add", "origin", main)
	gitDo(t, main, "worktree", "add", "-q", "-b", "side", filepath.Join(main, ".worktrees", "x"))
	head := copyGit(t, main, "rev-parse", "side")
	_, s := open(t, Copy, main)
	// The top's .git, as a copy made before 0.6.11 holds it: a clone of the
	// person's, its remote and its worktree's record (worktrees/x/gitdir)
	// naming the person's repo and worktree.
	if err := os.RemoveAll(filepath.Join(s.Dir, ".git")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := cloneTree(context.Background(), filepath.Join(main, ".git"), filepath.Join(s.Dir, ".git")); err != nil {
		t.Fatal(err)
	}
	pointer := read(t, filepath.Join(main, ".worktrees", "x", ".git"))
	fixture(t, s.Dir, map[string]string{".worktrees/x/.git": pointer, "own/f.txt": "f\n", "linked/f.txt": "f\n"})
	// A nested repo of the copy's own history whose remote is the person's
	// repo (Codex review, P1 3): a push from it reached the person's.
	gitDo(t, filepath.Join(s.Dir, "own"), "init", "-q")
	gitDo(t, filepath.Join(s.Dir, "own"), "add", "-A")
	gitDo(t, filepath.Join(s.Dir, "own"), "commit", "-qm", "own")
	gitDo(t, filepath.Join(s.Dir, "own"), "remote", "add", "origin", main)
	gitDo(t, filepath.Join(s.Dir, "linked"), "init", "-q")
	fixture(t, s.Dir, map[string]string{"elsewhere/f.txt": "f\n"})
	gitDo(t, filepath.Join(s.Dir, "elsewhere"), "init", "-q")
	gitDo(t, filepath.Join(s.Dir, "elsewhere"), "config", "core.worktree", main)
	// The same through an include, and through config.worktree.
	fixture(t, s.Dir, map[string]string{"included/f.txt": "f\n", "perworktree/f.txt": "f\n"})
	for _, d := range []string{"included", "perworktree"} {
		gitDo(t, filepath.Join(s.Dir, d), "init", "-q")
	}
	fixture(t, filepath.Join(s.Dir, "included", ".git"), map[string]string{"more": "[core]\n\tworktree = " + main + "\n"})
	gitDo(t, filepath.Join(s.Dir, "included"), "config", "include.path", "more")
	fixture(t, filepath.Join(s.Dir, "perworktree", ".git"), map[string]string{"config.worktree": "[core]\n\tworktree = " + main + "\n"})
	gitDo(t, filepath.Join(s.Dir, "perworktree"), "config", "extensions.worktreeConfig", "true")
	objects := filepath.Join(s.Dir, "linked", ".git", "objects")
	if err := os.RemoveAll(objects); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(main, ".git", "objects"), objects); err != nil {
		t.Fatal(err)
	}
	s.NoGitBelow = false
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	return main, head, s
}

// Codex review, P1 (2026-12-04): a copy made before 0.6.11 kept a nested
// worktree's .git file naming the person's repo, and a commit there moved
// the person's branch. Loading it cleans it first, whatever loads it, to the
// rule a new copy holds: every .git below the top goes, whatever it holds
// (Codex review round 4, P1 3: one kept for its history pushed to the
// person's repo), and the top's clone of the person's .git is replaced by a
// repo of the copy's own (round 4, P1 1), the copy's commits kept. The
// record is marked.
func TestLoadCleansAnOldCopy(t *testing.T) {
	main, head, s := oldCopy(t)
	// A turn's commit in the old copy's top repo, kept by the clean.
	fixture(t, s.Dir, map[string]string{"turn.txt": "turn\n"})
	gitDo(t, s.Dir, "add", "turn.txt")
	gitDo(t, s.Dir, "commit", "-qm", "the turn's")
	copyHead := copyGit(t, s.Dir, "rev-parse", "HEAD")
	// Loaded by a folder inside it, as a Direct turn or a command names it.
	got, err := Load(s.Workdir, filepath.Join(s.Dir, ".worktrees", "x"))
	if err != nil {
		t.Fatal(err)
	}
	if !got.NoGitBelow {
		t.Fatal("the loaded copy is not marked")
	}
	if exists(filepath.Join(s.Dir, ".worktrees", "x", ".git")) {
		t.Fatal("the old copy keeps the worktree's .git file")
	}
	if exists(filepath.Join(s.Dir, "linked", ".git")) {
		t.Fatal("the old copy keeps a .git that links the person's objects")
	}
	for _, d := range []string{"elsewhere", "included", "perworktree"} {
		if exists(filepath.Join(s.Dir, d, ".git")) {
			t.Fatalf("the old copy keeps %s/.git, whose work tree is outside it", d)
		}
	}
	if exists(filepath.Join(s.Dir, "own", ".git")) {
		t.Fatal("the old copy keeps a nested repo whose remote is the person's")
	}
	if read(t, filepath.Join(s.Dir, "own", "f.txt")) != "f\n" {
		t.Fatal("the nested repo's files went with its .git")
	}
	if !exists(filepath.Join(s.Dir, ".git", "HEAD")) {
		t.Fatal("the copy's top has no repo")
	}
	if got := copyGit(t, s.Dir, "rev-parse", "HEAD"); got != copyHead {
		t.Fatalf("the copy's commit was lost: HEAD %s, want %s", got, copyHead)
	}
	noPathOut(t, s.Dir, main)
	if exists(filepath.Join(s.Dir, ".git", "worktrees")) {
		t.Fatal("the copy's top repo keeps the person's worktree records")
	}
	before := stateUnder(t, filepath.Join(main, ".git"))
	wtFile := read(t, filepath.Join(main, ".worktrees", "x", ".git"))
	gitTry(s.Dir, "worktree", "repair")
	gitTry(s.Dir, "push", "origin", "HEAD:refs/heads/from-copy")
	gitTry(filepath.Join(s.Dir, "own"), "push", "origin", "HEAD:refs/heads/from-own")
	sameTree(t, "the person's repo", filepath.Join(main, ".git"), before)
	if read(t, filepath.Join(main, ".worktrees", "x", ".git")) != wtFile {
		t.Fatal("git in the copy rewrote the person's worktree .git file")
	}
	if rec, err := loadRecord(s.Workdir, s.ID); err != nil || !rec.NoGitBelow {
		t.Fatalf("the record is not marked: %v", err)
	}
	fixture(t, filepath.Join(s.Dir, ".worktrees", "x"), map[string]string{"turn.txt": "t\n"})
	gitTry(filepath.Join(s.Dir, ".worktrees", "x"), "add", "-A")
	gitTry(filepath.Join(s.Dir, ".worktrees", "x"), "commit", "-qm", "turn")
	if got := copyGit(t, main, "rev-parse", "side"); got != head {
		t.Fatalf("the person's branch moved: %s, was %s", got, head)
	}
}

// Codex review, P1 (2026-12-04): a clean that fails left the old copy for
// any job to run in. The load fails (ErrOldGit), the copy stays unmarked, and
// a later load cleans it once it can.
func TestLoadOfAnOldCopyThatCannotBeCleanedFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a folder whatever its mode")
	}
	_, _, s := oldCopy(t)
	locked := filepath.Join(s.Dir, "locked")
	if err := os.Mkdir(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o700) })
	if _, err := LoadID(s.Workdir, s.ID); !errors.Is(err, ErrOldGit) {
		t.Fatalf("the load of a copy it could not clean: %v, want ErrOldGit", err)
	}
	if rec, err := loadRecord(s.Workdir, s.ID); err != nil || rec.NoGitBelow {
		t.Fatalf("a copy the clean could not finish was marked: %v", err)
	}
	os.Chmod(locked, 0o700)
	if got, err := LoadID(s.Workdir, s.ID); err != nil || !got.NoGitBelow {
		t.Fatalf("a later load did not clean it: %v", err)
	}
	if exists(filepath.Join(s.Dir, ".worktrees", "x", ".git")) {
		t.Fatal("the old copy keeps the worktree's .git file")
	}
}

// Codex review, P1 (2026-12-04): a folder outside the workdir that links into
// an old copy was taken as no copy. LoadFolder follows the link.
func TestLoadFolderFollowsALinkIntoACopy(t *testing.T) {
	_, _, s := oldCopy(t)
	link := filepath.Join(t.TempDir(), "into")
	if err := os.Symlink(filepath.Join(s.Dir, ".worktrees", "x"), link); err != nil {
		t.Fatal(err)
	}
	got, err := LoadFolder(s.Workdir, link)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != s.ID || got.Workdir != s.Workdir {
		t.Fatalf("loaded %s in %s, want %s in %s", got.ID, got.Workdir, s.ID, s.Workdir)
	}
	if exists(filepath.Join(s.Dir, ".worktrees", "x", ".git")) {
		t.Fatal("the old copy reached through a link keeps the worktree's .git file")
	}
}

// Codex review, P1 (2026-12-04): a snapshot a folder side before 0.6.11
// took can hold a nested worktree's .git file. No copy is built from it.
func TestSnapshotWithGitBelowTheTopRefused(t *testing.T) {
	dir := t.TempDir()
	st, err := blobs.Open(filepath.Join(dir, "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	snap := workspace.Empty()
	for rel, c := range map[string]string{"a.txt": "a\n", "wt/.git": "gitdir: /elsewhere/.git/worktrees/wt\n"} {
		h, err := st.PutBytes([]byte(c))
		if err != nil {
			t.Fatal(err)
		}
		snap.Set(rel, workspace.File{Size: int64(len(c)), Mode: 0o644, Hash: h})
	}
	root, trees, ok := workspace.ContentTrees(snap)
	if !ok {
		t.Fatal("no content trees")
	}
	for _, b := range trees {
		if _, err := st.PutBytes(b); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := Get(Copy)
	work := filepath.Join(dir, "worktrees")
	if s, err := b.Open(Request{ID: "job_1", Workdir: work, Snapshot: &Snapshot{ID: root, Blobs: st}}); !errors.Is(err, ErrSnapshot) {
		if err == nil {
			b.Close(s)
		}
		t.Fatalf("a copy from a snapshot holding a .git below its top: %v, want ErrSnapshot", err)
	}
	if exists(filepath.Join(work, "job_1", "wt", ".git")) {
		t.Fatal("the refused copy left the .git file")
	}
}

// Codex review, P2 (2026-12-04): a fork of a copy of several folders took
// each folder's .git for one below the top and removed it. Each stays.
func TestForkOfPlacesKeepsEachFoldersRepo(t *testing.T) {
	one, two := t.TempDir(), t.TempDir()
	commitIn(t, one, map[string]string{"build/a.go": "package a\n"})
	commitIn(t, two, map[string]string{"b.txt": "b\n"})
	b, _ := Get(Copy)
	work := filepath.Join(t.TempDir(), "worktrees")
	s, err := b.Open(Request{ID: "job_1", Workdir: work, Places: []Place{{Name: "one", Folder: one, Ref: "fld_1"}, {Name: "two", Folder: two, Ref: "fld_2"}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close(s) })
	c, err := b.Checkpoint(s, "t1")
	if err != nil {
		t.Fatal(err)
	}
	f, err := b.Open(Request{ID: "job_2", Workdir: work, From: s, FromCheckpoint: c.Name})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close(f) })
	for _, name := range []string{"one", "two"} {
		if !exists(filepath.Join(f.Dir, name, ".git", "HEAD")) {
			t.Fatalf("the fork lost %s's repo", name)
		}
	}
	// one tracks build/, so a new file there is the work, as in the source.
	fixture(t, filepath.Join(f.Dir, "one"), map[string]string{"build/b.go": "package a\n"})
	if _, err := b.Checkpoint(f, "t2"); err != nil {
		t.Fatal(err)
	}
	if names := strings.Join(changesetNames(t, f, "t2"), ","); names != "one/build/b.go" {
		t.Fatalf("the fork's changeset: %q, want one/build/b.go", names)
	}
}

// Codex review, P1 (2026-12-04): a fork of a copy whose nested repo's .git
// went took that repo's folder by the top's rules alone, so a folder the top
// ignores left the repo's files out of the fork's work. The rules kept for
// it come with the fork.
func forkKeepsNestedRules(t *testing.T, backend string) {
	folder := t.TempDir()
	commitIn(t, folder, map[string]string{"top.txt": "top\n", ".gitignore": "vendor/\n"})
	commitIn(t, filepath.Join(folder, "vendor"), map[string]string{"code.go": "package v\n"})
	b, s := open(t, backend, folder)
	name, err := Freeze(s, "cp_1")
	if err != nil {
		t.Fatal(err)
	}
	cb, _ := Get(Copy)
	f, err := cb.Open(Request{ID: "job_fork", Workdir: s.Workdir, From: s, FromCheckpoint: name})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cb.Close(f) })
	_ = b
	if read(t, filepath.Join(f.Dir, "vendor", "code.go")) != "package v\n" {
		t.Fatal("the fork lacks the nested repo's file")
	}
	fixture(t, f.Dir, map[string]string{"vendor/code.go": "package v // turn\n"})
	if _, err := cb.Checkpoint(f, "t1"); err != nil {
		t.Fatal(err)
	}
	if names := strings.Join(changesetNames(t, f, "t1"), ","); names != "vendor/code.go" {
		t.Fatalf("the fork's changeset: %q, want vendor/code.go", names)
	}
}

func TestForkOfACopyKeepsNestedRules(t *testing.T) { forkKeepsNestedRules(t, Copy) }

// CodeRabbit finding (2026-12-04): a folder inside an overlay copy
// is not on the disk while the copy is unmounted. LoadFolder still finds the
// copy, through the folders above it.
func TestLoadFolderFindsACopyByAPathNotOnDisk(t *testing.T) {
	folder := t.TempDir()
	fixture(t, folder, map[string]string{"a.txt": "a\n"})
	_, s := open(t, Copy, folder)
	got, err := LoadFolder(s.Workdir, filepath.Join(s.Dir, "not", "yet"))
	if err != nil || got.ID != s.ID {
		t.Fatalf("a path not on disk inside the copy: %v", err)
	}
}

// CodeRabbit finding (2026-12-04): a job that opens a copy by the id of an
// old copy it cannot clean gets ErrOldGit, and the old copy stays where it
// is, never moved aside for a new one made from the folder.
func TestOpenOverAnOldCopyThatCannotBeCleanedKeepsIt(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a folder whatever its mode")
	}
	main, _, s := oldCopy(t)
	fixture(t, s.Dir, map[string]string{"work.txt": "the turn's\n"})
	locked := filepath.Join(s.Dir, "-locked")
	if err := os.Mkdir(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o700) })
	b, _ := Get(Copy)
	if _, err := b.Open(Request{ID: s.ID, Workdir: s.Workdir, Folder: main}); !errors.Is(err, ErrOldGit) {
		t.Fatalf("Open over an old copy it cannot clean: %v, want ErrOldGit", err)
	}
	if read(t, filepath.Join(s.Dir, "work.txt")) != "the turn's\n" {
		t.Fatal("the old copy was moved aside")
	}
}

// Codex review round 4, P1 1 (2026-12-04): a copy of a normal clone kept the
// clone's .git: its worktrees/x/gitdir named the person's worktree, and git
// worktree repair in the copy rewrote the person's .git file; its remote and
// hooks were the person's. The top gets a repo of its own, on every backend
// that copies a folder: the same branch, commit and status, nothing that
// leads out.
func TestCopyOfACloneHasItsOwnRepo(t *testing.T) { cloneOwnRepo(t, Copy) }

func cloneOwnRepo(t *testing.T, backend string) {
	main := t.TempDir()
	commitIn(t, main, map[string]string{"a.txt": "a\n", ".gitignore": ".worktrees/\n*.log\n"})
	gitDo(t, main, "remote", "add", "origin", main)
	gitDo(t, main, "fetch", "-q", "origin")
	fixture(t, main, map[string]string{".git/hooks/post-commit": "#!/bin/sh\ntouch " + filepath.Join(main, "HOOK_RAN") + "\n"})
	os.Chmod(filepath.Join(main, ".git", "hooks", "post-commit"), 0o755)
	gitDo(t, main, "worktree", "add", "-q", "-b", "side", filepath.Join(main, ".worktrees", "x"))
	fixture(t, main, map[string]string{"a.txt": "a changed\n", "new.txt": "n\n", "x.log": "l\n"})
	want := copyGit(t, main, "status", "--porcelain")
	head := copyGit(t, main, "rev-parse", "HEAD")
	branch := copyGit(t, main, "symbolic-ref", "HEAD")
	_, s := open(t, backend, main)
	if got := copyGit(t, s.Dir, "status", "--porcelain"); got != want {
		t.Fatalf("status in the copy:\n%s\nwant:\n%s", got, want)
	}
	if copyGit(t, s.Dir, "rev-parse", "HEAD") != head || copyGit(t, s.Dir, "symbolic-ref", "HEAD") != branch {
		t.Fatal("the copy's repo is not at the folder's branch and commit")
	}
	// The branch is git's default, not always main: commitIn does not name it.
	if copyGit(t, s.Dir, "rev-parse", "refs/remotes/origin/"+strings.TrimPrefix(branch, "refs/heads/")) != head {
		t.Fatal("the copy's repo lost the remote branch refs")
	}
	noPathOut(t, s.Dir, main)
	if exists(filepath.Join(s.Dir, ".git", "worktrees")) {
		t.Fatal("the copy's repo keeps the person's worktree records")
	}
	before := stateUnder(t, filepath.Join(main, ".git"))
	wtFile := read(t, filepath.Join(main, ".worktrees", "x", ".git"))
	gitTry(s.Dir, "worktree", "repair")
	gitInCopy(t, s.Dir)
	sameTree(t, "the person's repo", filepath.Join(main, ".git"), before)
	if read(t, filepath.Join(main, ".worktrees", "x", ".git")) != wtFile {
		t.Fatal("git in the copy rewrote the person's worktree .git file")
	}
	if exists(filepath.Join(main, "HOOK_RAN")) {
		t.Fatal("a commit in the copy ran the person's hook")
	}
}

// Codex review round 4, P1 1: a clone whose object store is a link (moved to
// another disk) gave the copy a link into the person's objects, and git
// hash-object -w in the copy wrote there. The copy gets no repo.
func TestCopyOfACloneWithLinkedObjectsGetsNoRepo(t *testing.T) {
	main := t.TempDir()
	commitIn(t, main, map[string]string{"a.txt": "a\n"})
	store := filepath.Join(t.TempDir(), "objects")
	if err := os.Rename(filepath.Join(main, ".git", "objects"), store); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(store, filepath.Join(main, ".git", "objects")); err != nil {
		t.Fatal(err)
	}
	before := stateUnder(t, store)
	_, s := open(t, Copy, main)
	if exists(filepath.Join(s.Dir, ".git")) {
		t.Fatal("the copy kept a repo whose objects are a link out")
	}
	fixture(t, s.Dir, map[string]string{"w.txt": "written\n"})
	gitTry(s.Dir, "hash-object", "-w", "w.txt")
	sameTree(t, "the person's object store", store, before)
}

// CodeRabbit finding (2026-12-04): cleaning an old copy's top repo could
// remove it before its replacement was in place, and a turn's commits there
// went with it. A top repo that cannot be rebuilt (here its objects borrow
// from another store) refuses the load and stays whole.
func TestOldCopyTopThatCannotBeRebuiltKeepsItsHistory(t *testing.T) {
	_, _, s := oldCopy(t)
	fixture(t, s.Dir, map[string]string{"turn.txt": "turn\n", ".git/objects/info/alternates": "/elsewhere/objects\n"})
	gitDo(t, s.Dir, "add", "turn.txt")
	gitDo(t, s.Dir, "commit", "-qm", "the turn's")
	head := copyGit(t, s.Dir, "rev-parse", "HEAD")
	before := stateUnder(t, filepath.Join(s.Dir, ".git"))
	if _, err := LoadID(s.Workdir, s.ID); !errors.Is(err, ErrOldGit) {
		t.Fatalf("the load of an old copy whose top repo cannot be rebuilt: %v, want ErrOldGit", err)
	}
	sameTree(t, "the old copy's top repo", filepath.Join(s.Dir, ".git"), before)
	if copyGit(t, s.Dir, "rev-parse", "HEAD") != head {
		t.Fatal("the turn's commit was lost")
	}
}

// A swap stopped between its two renames (the old repo moved to its kept
// path, the new one not yet in place) is undone by the next call, which then
// rebuilds: the copy's commits are there.
func TestRebuildOwnTopRecoversAStoppedSwap(t *testing.T) {
	_, _, s := oldCopy(t)
	fixture(t, s.Dir, map[string]string{"turn.txt": "turn\n"})
	gitDo(t, s.Dir, "add", "turn.txt")
	gitDo(t, s.Dir, "commit", "-qm", "the turn's")
	head := copyGit(t, s.Dir, "rev-parse", "HEAD")
	sum := sha256.Sum256([]byte(s.Root))
	kept := filepath.Join(s.gitScratch(), "kept-"+hex.EncodeToString(sum[:8]))
	if err := os.MkdirAll(s.gitScratch(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(s.Root, ".git"), kept); err != nil {
		t.Fatal(err)
	}
	if err := rebuildOwnTop(context.Background(), s.Root, s.gitScratch(), s.oldTopGit(s.Root)); err != nil {
		t.Fatal(err)
	}
	if exists(kept) {
		t.Fatal("the kept repo is still there")
	}
	if copyGit(t, s.Dir, "rev-parse", "HEAD") != head {
		t.Fatal("the turn's commit was lost")
	}
	noPathOut(t, s.Dir)
}

// CodeRabbit finding (2026-12-04): cleaning an old copy removed a nested
// repo's .git before it read the rules of a submodule inside it, whose .git
// file names a folder in that .git (inner/.git/modules/sub), so the
// submodule's rules were lost. Every repo's rules are read before any .git
// goes.
func TestOldCopySubmoduleInANestedRepoKeepsItsRules(t *testing.T) {
	_, _, s := oldCopy(t)
	lib := t.TempDir()
	commitIn(t, lib, map[string]string{"lib.go": "package lib\n"})
	inner := filepath.Join(s.Dir, "inner")
	commitIn(t, inner, map[string]string{"a.txt": "a\n"})
	gitDo(t, inner, "submodule", "add", "-q", lib, "sub")
	if got := read(t, filepath.Join(inner, "sub", ".git")); !strings.Contains(got, ".git/modules/sub") {
		t.Fatalf("the submodule's .git file: %q", got)
	}
	if _, err := LoadID(s.Workdir, s.ID); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"inner", "inner/sub"} {
		if !exists(filepath.Join(s.nestedGitDir(rel), "index")) {
			t.Fatalf("the rules of %s were not kept", rel)
		}
	}
	if exists(filepath.Join(inner, ".git")) || exists(filepath.Join(inner, "sub", ".git")) {
		t.Fatal("a .git below the top stays")
	}
}

// Codex review round 5, P1 1 (2026-12-04): frozen files kept before 0.6.11
// (Freeze, a copy with no private git, as an overlay) can hold the person's
// cloned .git, its worktree records and remote naming the person's repo. The
// load cleans the live copy, not its frozen files, and a fork from them kept
// that .git. A fork rebuilds each top's repo from whatever its files hold.
func forkRebuildsAFrozenTop(t *testing.T, backend string) {
	main := t.TempDir()
	commitIn(t, main, map[string]string{"a.txt": "a\n", ".gitignore": ".worktrees/\n"})
	gitDo(t, main, "remote", "add", "origin", main)
	gitDo(t, main, "worktree", "add", "-q", "-b", "side", filepath.Join(main, ".worktrees", "x"))
	_, s := open(t, backend, main)
	if s.hasShadow() {
		t.Skip("this backend keeps a private git: a fork is made from it, never from frozen files")
	}
	name, err := Freeze(s, "cp_1")
	if err != nil {
		t.Fatal(err)
	}
	frozen := filepath.Join(s.frozenDir(name), ".git")
	if err := os.RemoveAll(frozen); err != nil {
		t.Fatal(err)
	}
	if _, _, err := cloneTree(context.Background(), filepath.Join(main, ".git"), frozen); err != nil {
		t.Fatal(err)
	}
	cb, _ := Get(Copy)
	f, err := cb.Open(Request{ID: "job_fork", Workdir: s.Workdir, From: s, FromCheckpoint: name})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cb.Close(f) })
	noPathOut(t, f.Dir, main)
	if exists(filepath.Join(f.Dir, ".git", "worktrees")) {
		t.Fatal("the fork's repo keeps the person's worktree records")
	}
	before := stateUnder(t, filepath.Join(main, ".git"))
	wtFile := read(t, filepath.Join(main, ".worktrees", "x", ".git"))
	gitTry(f.Dir, "worktree", "repair")
	gitTry(f.Dir, "push", "origin", "HEAD:refs/heads/from-fork")
	sameTree(t, "the person's repo", filepath.Join(main, ".git"), before)
	if read(t, filepath.Join(main, ".worktrees", "x", ".git")) != wtFile {
		t.Fatal("git in the fork rewrote the person's worktree .git file")
	}
}

func TestForkOfAWorktreeRebuildsAFrozenTop(t *testing.T) { forkRebuildsAFrozenTop(t, Git) }

// Codex review round 5, P1 2 (2026-12-04): the clean of a copy made before
// 0.6.11 removed a nested repo's .git, and with it a turn's commits on a
// branch no file in the copy shows. Its .git folder is kept in the copy's
// state, out of the work.
func TestOldCopyNestedHistoryIsKept(t *testing.T) {
	_, _, s := oldCopy(t)
	inner := filepath.Join(s.Dir, "inner")
	commitIn(t, inner, map[string]string{"a.txt": "a\n"})
	gitDo(t, inner, "checkout", "-q", "-b", "wip")
	fixture(t, inner, map[string]string{"wip.txt": "the turn's work\n"})
	gitDo(t, inner, "add", "wip.txt")
	gitDo(t, inner, "commit", "-qm", "wip")
	wip := copyGit(t, inner, "rev-parse", "wip")
	gitDo(t, inner, "checkout", "-q", "-")
	if _, err := LoadID(s.Workdir, s.ID); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(inner, ".git")) {
		t.Fatal("the nested .git stays in the copy")
	}
	kept := filepath.Join(s.oldNestedGit(), "inner", ".git")
	cmd := exec.Command("git", "--git-dir="+kept, "rev-parse", "wip")
	if out, err := cmd.Output(); err != nil || strings.TrimSpace(string(out)) != wip {
		t.Fatalf("the nested repo's branch was lost: %q %v", out, err)
	}
	fixture(t, s.Dir, map[string]string{"top.txt": "t\n"})
	b, _ := Get(Copy)
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	for _, n := range changesetNames(t, s, "t1") {
		if strings.Contains(n, ".git/") {
			t.Fatalf("the changeset holds %s", n)
		}
	}
}

// Codex review round 5, P1 3 (2026-12-04): a clone whose repo cannot be
// rebuilt in the copy (its objects borrow from another store) left the copy
// with no repo and no saved rules, so a tracked file in a folder left out by
// default (build/) dropped out of the work. The top's rules are saved
// whatever the repo is.
func TestCopyOfAnUnbuildableCloneKeepsTrackedFiles(t *testing.T) {
	main := t.TempDir()
	commitIn(t, main, map[string]string{"a.txt": "a\n", "build/source.go": "package b\n"})
	fixture(t, main, map[string]string{".git/objects/info/alternates": t.TempDir() + "\n"})
	b, s := open(t, Copy, main)
	if exists(filepath.Join(s.Dir, ".git")) {
		t.Fatal("the copy kept a repo whose objects borrow from elsewhere")
	}
	fixture(t, s.Dir, map[string]string{"build/source.go": "package b // turn\n"})
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	if names := strings.Join(changesetNames(t, s, "t1"), ","); names != "build/source.go" {
		t.Fatalf("the changeset: %q, want build/source.go", names)
	}
}

// CodeRabbit finding (2026-12-04): a clean stopped after a nested .git was
// kept whole but before its removal finished, then run again, replaced the
// whole archive with what was left. A kept folder is only ever whole, and
// the next run keeps it and finishes the removal.
func TestKeepAsideKeepsAWholeArchiveOnARetry(t *testing.T) {
	dir := t.TempDir()
	to := filepath.Join(dir, "kept", "inner", ".git")
	fixture(t, to, map[string]string{"refs/heads/wip": "abc\n", "HEAD": "ref: refs/heads/main\n"})
	p := filepath.Join(dir, "work", "inner", ".git")
	fixture(t, p, map[string]string{"HEAD": "ref: refs/heads/main\n"}) // what a stopped removal left
	before := stateUnder(t, to)
	if err := keepAside(context.Background(), p, to); err != nil {
		t.Fatal(err)
	}
	sameTree(t, "the kept archive", to, before)
	if exists(p) {
		t.Fatal("the rest of the nested .git stays in the work")
	}
}

// CodeRabbit finding (2026-12-04): a submodule's .git file names a folder
// in the .git of the repo above it (inner/.git/modules/sub). Where that
// folder is gone (moved aside by a clean, or never in the files a fork is
// made from) the rules already kept for the submodule, as a fork takes them
// from its source, were replaced with nothing. Rules are saved only from a
// git folder that is there. (Codex review, P3: the test went through the
// clean of an old copy, where an earlier skip hid this one; it now takes the
// path with no such skip.)
func TestOldCopyCleanRunAgainKeepsSavedRules(t *testing.T) {
	dst := t.TempDir()
	lib := t.TempDir()
	commitIn(t, lib, map[string]string{"lib.go": "package lib\n"})
	inner := filepath.Join(dst, "inner")
	commitIn(t, inner, map[string]string{"a.txt": "a\n"})
	gitDo(t, inner, "submodule", "add", "-q", lib, "sub")
	state := t.TempDir()
	// One folder per repo, none inside another, as nestedGitDir names them.
	saveTo := func(rel string) string { return filepath.Join(state, strings.ReplaceAll(rel, "/", "_")) }
	if err := saveGitRules(gitDirOf(filepath.Join(inner, "sub")), saveTo("inner/sub")); err != nil {
		t.Fatal(err)
	}
	if err := saveGitRules(gitDirOf(inner), saveTo("inner")); err != nil {
		t.Fatal(err)
	}
	saved := filepath.Join(saveTo("inner/sub"), "index")
	want := read(t, saved)
	if want == "<missing>" {
		t.Fatal("the fixture saved no index for the submodule")
	}
	// inner/.git is gone; its submodule's .git file still names a folder in it.
	if err := os.RemoveAll(filepath.Join(inner, ".git")); err != nil {
		t.Fatal(err)
	}
	if err := leaveOutNestedGit(context.Background(), dst, dst, nil, saveTo); err != nil {
		t.Fatal(err)
	}
	if read(t, saved) != want {
		t.Fatal("the submodule's saved rules were lost")
	}
	if exists(filepath.Join(inner, "sub", ".git")) {
		t.Fatal("the submodule's .git stays")
	}
}

// Codex review round 6, P1 (2026-12-04): a clean of an old copy stopped
// while saving a nested repo's rules left a part-written rules folder, which
// the next run took as saved, and the repo's index was never kept. Rules are
// written beside their place and renamed into it once whole.
func TestOldCopyFailedRulesSaveIsSavedAgain(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file whatever its mode")
	}
	_, _, s := oldCopy(t)
	inner := filepath.Join(s.Dir, "inner")
	commitIn(t, inner, map[string]string{"a.txt": "a\n"})
	want := read(t, filepath.Join(inner, ".git", "index"))
	index := filepath.Join(inner, ".git", "index")
	if err := os.Chmod(index, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadID(s.Workdir, s.ID); !errors.Is(err, ErrOldGit) {
		t.Fatalf("a clean that cannot save a repo's rules: %v, want ErrOldGit", err)
	}
	if exists(s.nestedGitDir("inner")) {
		t.Fatal("a part-saved rules folder was left in place")
	}
	if err := os.Chmod(index, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadID(s.Workdir, s.ID); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(s.nestedGitDir("inner"), "index")) != want {
		t.Fatal("the nested repo's index was not saved")
	}
}

// Codex review round 6, P1 (2026-12-04): keeping a nested .git across a
// mount copied it, skipped a file it could not read without saying so, and
// then removed the original: an object only that repo held was lost. The
// copy fails on any file it would leave out, and the original stays.
func TestKeepAsideCopyFailsOnAFileItCannotRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file whatever its mode")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "work", "inner", ".git")
	fixture(t, p, map[string]string{"HEAD": "ref: refs/heads/main\n", "objects/ab/cdef": "the only copy"})
	obj := filepath.Join(p, "objects", "ab", "cdef")
	if err := os.Chmod(obj, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(obj, 0o644) })
	to := filepath.Join(dir, "kept", "inner", ".git")
	// The copy a rename that fails across a mount falls back to.
	if err := keepAsideByCopy(context.Background(), p, to); err == nil {
		t.Fatal("the copy left a file out and went on")
	}
	if !exists(obj) {
		t.Fatal("the original was removed after a file was left out")
	}
	if exists(to) {
		t.Fatal("a part copy was kept as the archive")
	}
}

// CodeRabbit finding (2026-12-04): the rebuild of an old copy's top repo
// carried refs/stash but not its reflog, so every stash but the latest was
// lost with the old repo. The old repo is kept in the copy's state.
func TestOldCopyTopStashesAreKept(t *testing.T) {
	_, _, s := oldCopy(t)
	for _, v := range []string{"one", "two"} {
		fixture(t, s.Dir, map[string]string{"a.txt": v + "\n"})
		gitDo(t, s.Dir, "stash", "-q")
	}
	if _, err := LoadID(s.Workdir, s.ID); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "--git-dir="+s.oldTopGit(s.Root), "stash", "list")
	out, err := cmd.Output()
	if err != nil || len(strings.Split(strings.TrimSpace(string(out)), "\n")) != 2 {
		t.Fatalf("the old repo's stashes: %q %v, want two", out, err)
	}
}

// CodeRabbit finding (2026-12-04): a clean stopped while removing a nested
// .git across a mount, after its index went, then run again, saved that
// repo's rules again from what was left and lost its index. A .git already
// kept aside is a run that stopped: its rules stay as that run saved them.
func TestOldCopyCleanRunAgainKeepsANestedIndex(t *testing.T) {
	_, _, s := oldCopy(t)
	inner := filepath.Join(s.Dir, "inner")
	commitIn(t, inner, map[string]string{"a.txt": "a\n"})
	if err := saveGitRules(filepath.Join(inner, ".git"), s.nestedGitDir("inner")); err != nil {
		t.Fatal(err)
	}
	want := read(t, filepath.Join(s.nestedGitDir("inner"), "index"))
	// The first run kept it whole, then stopped part way through its removal.
	if err := os.MkdirAll(filepath.Join(s.oldNestedGit(), "inner"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := cloneTree(context.Background(), filepath.Join(inner, ".git"), filepath.Join(s.oldNestedGit(), "inner", ".git")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(inner, ".git", "index")); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadID(s.Workdir, s.ID); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(s.nestedGitDir("inner"), "index")) != want {
		t.Fatal("the nested repo's saved index was lost")
	}
}

// CodeRabbit finding (2026-12-04): a run of the clean stopped after a
// submodule's index went (inside the .git of the repo above it), then run
// again, removed the rules the first run saved for it. The clean of an old
// copy saves each repo's rules once.
func TestOldCopyCleanRunAgainKeepsASubmodulesRules(t *testing.T) {
	_, _, s := oldCopy(t)
	lib := t.TempDir()
	commitIn(t, lib, map[string]string{"lib.go": "package lib\n"})
	inner := filepath.Join(s.Dir, "inner")
	commitIn(t, inner, map[string]string{"a.txt": "a\n"})
	gitDo(t, inner, "submodule", "add", "-q", lib, "sub")
	if err := saveGitRules(gitDirOf(filepath.Join(inner, "sub")), s.nestedGitDir("inner/sub")); err != nil {
		t.Fatal(err)
	}
	saved := filepath.Join(s.nestedGitDir("inner/sub"), "index")
	want := read(t, saved)
	if err := os.Remove(filepath.Join(inner, ".git", "modules", "sub", "index")); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadID(s.Workdir, s.ID); err != nil {
		t.Fatal(err)
	}
	if read(t, saved) != want {
		t.Fatal("the submodule's saved index was lost")
	}
}

// CodeRabbit finding (2026-12-04): a clean that rebuilt one top and failed
// at the next rebuilt the first again when run again, a second copy of its
// objects. A top whose old repo is kept is done.
func TestOldCopyCleanRunAgainSkipsADoneTop(t *testing.T) {
	_, _, s := oldCopy(t)
	if err := os.MkdirAll(s.oldTopGit(s.Root), 0o700); err != nil {
		t.Fatal(err)
	}
	before := stateUnder(t, filepath.Join(s.Dir, ".git"))
	if _, err := LoadID(s.Workdir, s.ID); err != nil {
		t.Fatal(err)
	}
	sameTree(t, "a top already done", filepath.Join(s.Dir, ".git"), before)
}

// CodeRabbit finding (2026-12-04): a nested repo's info/exclude that could
// not be read was left out of its saved rules without an error, and the
// clean went on to move its .git aside: what it excludes became the work.
// The clean fails and the .git stays, for a later load once it can be read.
func TestOldCopyUnreadableExcludeFailsTheClean(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file whatever its mode")
	}
	_, _, s := oldCopy(t)
	inner := filepath.Join(s.Dir, "inner")
	commitIn(t, inner, map[string]string{"a.txt": "a\n"})
	fixture(t, inner, map[string]string{".git/info/exclude": "secret/\n"})
	exclude := filepath.Join(inner, ".git", "info", "exclude")
	if err := os.Chmod(exclude, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(exclude, 0o644) })
	if _, err := LoadID(s.Workdir, s.ID); !errors.Is(err, ErrOldGit) {
		t.Fatalf("a clean that cannot read a repo's exclude: %v, want ErrOldGit", err)
	}
	if !exists(filepath.Join(inner, ".git", "HEAD")) {
		t.Fatal("the nested .git was moved aside without its rules")
	}
}

// CodeRabbit finding (2026-12-04): a swap stopped after the new repo was in
// place, run again, kept the old repo aside and then started a second swap,
// whose own stop could leave the top with no repo. Once the old repo is kept
// the top is done: no second build.
func TestRebuildOwnTopFinishesAStoppedSwapWithoutBuildingAgain(t *testing.T) {
	_, _, s := oldCopy(t)
	if err := rebuildOwnTop(context.Background(), s.Root, s.gitScratch(), filepath.Join(t.TempDir(), "first")); err != nil {
		t.Fatal(err)
	}
	// As if it stopped before the old repo went aside: one is at kept.
	sum := sha256.Sum256([]byte(s.Root))
	kept := filepath.Join(s.gitScratch(), "kept-"+hex.EncodeToString(sum[:8]))
	fixture(t, kept, map[string]string{"HEAD": "ref: refs/heads/main\n"})
	before := stateUnder(t, filepath.Join(s.Root, ".git"))
	if err := rebuildOwnTop(context.Background(), s.Root, s.gitScratch(), s.oldTopGit(s.Root)); err != nil {
		t.Fatal(err)
	}
	sameTree(t, "the new repo in place", filepath.Join(s.Root, ".git"), before)
	if !exists(filepath.Join(s.oldTopGit(s.Root), "HEAD")) || exists(kept) {
		t.Fatal("the old repo was not kept aside")
	}
}

// CodeRabbit finding (2026-12-04): a submodule whose git folder could not be
// looked at (a folder above it unsearchable) was taken as having none, so the
// clean removed its .git file with no rules saved. A git folder not seen is
// never taken as gone: the clean fails and the .git file stays.
func TestOldCopyUnseenSubmoduleGitFailsTheClean(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root searches a folder whatever its mode")
	}
	_, _, s := oldCopy(t)
	hidden := filepath.Join(t.TempDir(), "hidden")
	fixture(t, filepath.Join(hidden, "modules", "sub"), map[string]string{"HEAD": "ref: refs/heads/main\n"})
	fixture(t, s.Dir, map[string]string{"sub/f.txt": "f\n", "sub/.git": "gitdir: " + filepath.Join(hidden, "modules", "sub") + "\n"})
	if err := os.Chmod(hidden, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(hidden, 0o755) })
	if _, err := LoadID(s.Workdir, s.ID); !errors.Is(err, ErrOldGit) {
		t.Fatalf("a clean that cannot see a submodule's git folder: %v, want ErrOldGit", err)
	}
	if !exists(filepath.Join(s.Dir, "sub", ".git")) {
		t.Fatal("the submodule's .git went with no rules saved")
	}
}

// CodeRabbit finding (2026-12-04): a nested .git file that could not be read
// was taken as naming no repo, and the clean removed it with no rules saved.
// The clean fails and the file stays.
func TestOldCopyUnreadableGitFileFailsTheClean(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file whatever its mode")
	}
	_, _, s := oldCopy(t)
	other := t.TempDir()
	commitIn(t, other, map[string]string{"x.txt": "x\n"})
	pointer := filepath.Join(s.Dir, "sub", ".git")
	fixture(t, s.Dir, map[string]string{"sub/f.txt": "f\n", "sub/.git": "gitdir: " + filepath.Join(other, ".git") + "\n"})
	if err := os.Chmod(pointer, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(pointer, 0o644) })
	if _, err := LoadID(s.Workdir, s.ID); !errors.Is(err, ErrOldGit) {
		t.Fatalf("a clean that cannot read a .git file: %v, want ErrOldGit", err)
	}
	if !exists(pointer) {
		t.Fatal("the .git file went with no rules saved")
	}
}
