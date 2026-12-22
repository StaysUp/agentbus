package isolation

import (
	"context"
	"errors"
	"os"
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
	// Only the fixture's repo: testGitEnv drops every GIT_* the environment names.
	_ = gitCmd(append(base, args...)...).Run()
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
// the person's branch. Loading it, whatever loads it, is refused (ErrOldGit):
// nothing runs in it, and it is left as it is, unmarked, for the person to
// close. It is never repaired (his rule, 2026-12-17: no code converts data
// from an older release).
func TestLoadRefusesAnOldCopy(t *testing.T) {
	main, head, s := oldCopy(t)
	pointer := read(t, filepath.Join(s.Dir, ".worktrees", "x", ".git"))
	if _, err := Load(s.Workdir, filepath.Join(s.Dir, ".worktrees", "x")); !errors.Is(err, ErrOldGit) {
		t.Fatalf("the load of an old copy by a folder inside it: %v, want ErrOldGit", err)
	}
	if _, err := LoadID(s.Workdir, s.ID); !errors.Is(err, ErrOldGit) {
		t.Fatalf("the load of an old copy by its id: %v, want ErrOldGit", err)
	}
	if read(t, filepath.Join(s.Dir, ".worktrees", "x", ".git")) != pointer {
		t.Fatal("the refused copy was changed")
	}
	if rec, err := loadRecord(s.Workdir, s.ID); err != nil || rec.NoGitBelow {
		t.Fatalf("a refused copy was marked: %v", err)
	}
	if got := copyGit(t, main, "rev-parse", "side"); got != head {
		t.Fatalf("the person's branch moved: %s, was %s", got, head)
	}
}

// Codex review, P1 (2026-12-04): a folder outside the workdir that links into
// an old copy was taken as no copy. LoadFolder follows the link.
func TestLoadFolderFollowsALinkIntoACopy(t *testing.T) {
	main := t.TempDir()
	commitIn(t, main, map[string]string{"sub/a.txt": "a\n"})
	_, s := open(t, Copy, main)
	link := filepath.Join(t.TempDir(), "into")
	if err := os.Symlink(filepath.Join(s.Dir, "sub"), link); err != nil {
		t.Fatal(err)
	}
	got, err := LoadFolder(s.Workdir, link)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != s.ID || got.Workdir != s.Workdir {
		t.Fatalf("loaded %s in %s, want %s in %s", got.ID, got.Workdir, s.ID, s.Workdir)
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
// old copy gets ErrOldGit, and the old copy stays where it is, never moved
// aside for a new one made from the folder.
func TestOpenOverAnOldCopyKeepsIt(t *testing.T) {
	main, _, s := oldCopy(t)
	fixture(t, s.Dir, map[string]string{"work.txt": "the turn's\n"})
	b, _ := Get(Copy)
	if _, err := b.Open(Request{ID: s.ID, Workdir: s.Workdir, Folder: main}); !errors.Is(err, ErrOldGit) {
		t.Fatalf("Open over an old copy: %v, want ErrOldGit", err)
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

// Codex review round 5, P1 1 (2026-12-04): frozen files kept before 0.6.11
// (Freeze, a copy with no private git, as an overlay) can hold the person's
// cloned .git, its worktree records and remote naming the person's repo. The
// load cleans the live copy, not its frozen files, and a fork from them kept
// that .git. A fork rebuilds each top's repo from whatever its files hold.
func forkRebuildsAFrozenTop(t *testing.T, opener func(t *testing.T, folder string) (Backend, *Space)) {
	main := t.TempDir()
	commitIn(t, main, map[string]string{"a.txt": "a\n", ".gitignore": ".worktrees/\n"})
	gitDo(t, main, "remote", "add", "origin", main)
	gitDo(t, main, "worktree", "add", "-q", "-b", "side", filepath.Join(main, ".worktrees", "x"))
	_, s := opener(t, main)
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

// A copy built from a snapshot keeps no private git either: the same holds.
func TestForkOfASnapshotCopyRebuildsAFrozenTop(t *testing.T) {
	forkRebuildsAFrozenTop(t, openFromSnapshot)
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
