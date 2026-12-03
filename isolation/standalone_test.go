package isolation

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// gitIn runs git in dir and answers its output, trimmed.
func copyGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	// The developer's own git config never changes the answer.
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v %s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

// diskState is every entry under dir: its kind, mode, size and content hash
// (a link's target), so any write under it shows.
func stateUnder(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		switch {
		case fi.Mode()&fs.ModeSymlink != 0:
			l, _ := os.Readlink(p)
			out[rel] = "link " + l
		case fi.IsDir():
			out[rel] = fmt.Sprintf("dir %v", fi.Mode())
		default:
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			out[rel] = fmt.Sprintf("file %v %d %x %d", fi.Mode(), fi.Size(), sha256.Sum256(b), fi.ModTime().UnixNano())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// sameTree fails t when dir no longer has the entries before held.
func sameTree(t *testing.T, what, dir string, before map[string]string) {
	t.Helper()
	after := stateUnder(t, dir)
	var diff []string
	for p, v := range before {
		if after[p] != v {
			diff = append(diff, p)
		}
	}
	for p := range after {
		if _, ok := before[p]; !ok {
			diff = append(diff, p)
		}
	}
	sort.Strings(diff)
	if len(diff) > 0 {
		t.Fatalf("%s changed: %v", what, diff)
	}
}

// noPathOut fails t when anything in the copy's .git leads outside the copy:
// a file holding one of outside's paths, a link, a commondir or gitdir file,
// alternates, a hook, a remote, or a core.worktree.
func noPathOut(t *testing.T, copyDir string, outside ...string) {
	t.Helper()
	gitDir := filepath.Join(copyDir, ".git")
	fi, err := os.Lstat(gitDir)
	if err != nil || !fi.IsDir() {
		t.Fatalf("the copy's .git is not a folder: %v", err)
	}
	var needles [][]byte
	for _, o := range outside {
		needles = append(needles, []byte(o))
		if r, err := filepath.EvalSymlinks(o); err == nil {
			needles = append(needles, []byte(r))
		}
	}
	err = filepath.WalkDir(gitDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(gitDir, p)
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			t.Errorf(".git/%s is a link", rel)
		case d.Name() == "commondir" || d.Name() == "gitdir" || d.Name() == "alternates" || d.Name() == "http-alternates":
			t.Errorf(".git/%s is there", rel)
		case strings.HasPrefix(rel, "hooks"+string(filepath.Separator)):
			t.Errorf(".git/%s: a hook", rel)
		case d.Type().IsRegular():
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			for _, n := range needles {
				if bytes.Contains(b, n) {
					t.Errorf(".git/%s names %s", rel, n)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := copyGit(t, copyDir, "config", "--local", "--list")
	for _, k := range []string{"remote.", "core.worktree", "core.hookspath", "include", "core.fsmonitor", "core.sshcommand"} {
		if strings.Contains(strings.ToLower(cfg), k) {
			t.Errorf("the copy's config sets %s:\n%s", k, cfg)
		}
	}
}

// gitInCopy runs, in the copy, the git a turn might: commit, branch, tag,
// gc, a config change, a worktree prune, a push with no remote.
func gitInCopy(t *testing.T, dir string) {
	t.Helper()
	fixture(t, dir, map[string]string{"turn.txt": "turn\n"})
	gitDo(t, dir, "add", "-A")
	gitDo(t, dir, "commit", "-qm", "the turn's")
	gitDo(t, dir, "branch", "turn-branch")
	gitDo(t, dir, "tag", "turn-tag")
	gitDo(t, dir, "config", "turn.key", "v")
	gitDo(t, dir, "worktree", "prune")
	gitDo(t, dir, "gc", "-q")
	if err := exec.Command("git", "-C", dir, "push", "origin", "HEAD").Run(); err == nil {
		t.Fatal("a push from the copy worked")
	}
}

// worktreeOf makes a repo with a commit and a remote that is a path to
// itself, a hook and a worktree on branch feature with an uncommitted
// change, a staged file and an untracked one. It answers the repo and the
// worktree.
func worktreeOf(t *testing.T) (string, string) {
	t.Helper()
	main := t.TempDir()
	commitIn(t, main, map[string]string{"a.txt": "a0\n", "b.txt": "b0\n", ".gitignore": "*.log\n"})
	gitDo(t, main, "remote", "add", "origin", main)
	gitDo(t, main, "fetch", "-q", "origin")
	gitDo(t, main, "remote", "set-head", "origin", "-a")
	gitDo(t, main, "config", "user.email", "person@example.com")
	fixture(t, main, map[string]string{".git/hooks/post-commit": "#!/bin/sh\ntouch " + filepath.Join(main, "HOOK_RAN") + "\n"})
	os.Chmod(filepath.Join(main, ".git", "hooks", "post-commit"), 0o755)
	wt := filepath.Join(t.TempDir(), "wt")
	gitDo(t, main, "worktree", "add", "-q", "-b", "feature", wt)
	fixture(t, wt, map[string]string{"a.txt": "a1\n", "staged.txt": "s\n", "new.txt": "n\n", "x.log": "l\n"})
	gitDo(t, wt, "add", "staged.txt")
	return main, wt
}

// A copy of a git worktree has a repo of its own: the worktree's branch and
// commit, its uncommitted changes in git status, no path back to the
// person's repo, and git there writes nothing of the person's. Apply after
// a turn that committed in the copy changes the worktree's files only.
// Before, the copy had no repo at all.
func TestCopyOfAWorktreeHasItsOwnRepo(t *testing.T) { worktreeOwnRepo(t, Copy) }

// worktreeOwnRepo is TestCopyOfAWorktreeHasItsOwnRepo on the backend named.
func worktreeOwnRepo(t *testing.T, backend string) {
	main, wt := worktreeOf(t)
	want := copyGit(t, wt, "status", "--porcelain")
	head := copyGit(t, wt, "rev-parse", "HEAD")
	// Taken before Open: building the copy's repo writes nothing of the
	// person's either.
	before := stateUnder(t, filepath.Join(main, ".git"))
	wtBefore := stateUnder(t, wt)
	b, s := open(t, backend, wt)
	sameTree(t, "the worktree, by Open", wt, wtBefore)
	if got := copyGit(t, s.Dir, "rev-parse", "--is-inside-work-tree"); got != "true" {
		t.Fatalf("inside a work tree: %q", got)
	}
	if got := copyGit(t, s.Dir, "rev-parse", "--abbrev-ref", "HEAD"); got != "feature" {
		t.Fatalf("branch %q, want feature", got)
	}
	if got := copyGit(t, s.Dir, "rev-parse", "HEAD"); got != head {
		t.Fatalf("HEAD %s, want %s", got, head)
	}
	if got := copyGit(t, s.Dir, "status", "--porcelain"); got != want {
		t.Fatalf("status in the copy:\n%s\nwant:\n%s", got, want)
	}
	trunk := copyGit(t, main, "rev-parse", "--abbrev-ref", "HEAD")
	if got := copyGit(t, s.Dir, "rev-parse", "origin/"+trunk, trunk); got == "" {
		t.Fatal("the remote branch and master are not refs of the copy")
	}
	if got := copyGit(t, s.Dir, "symbolic-ref", "refs/remotes/origin/HEAD"); got != "refs/remotes/origin/"+trunk {
		t.Fatalf("origin/HEAD: %q", got)
	}
	if got := copyGit(t, s.Dir, "config", "user.email"); got != "person@example.com" {
		t.Fatalf("user.email: %q", got)
	}
	noPathOut(t, s.Dir, main, wt)

	wtGitFile := read(t, filepath.Join(wt, ".git"))
	gitInCopy(t, s.Dir)
	sameTree(t, "the person's repo", filepath.Join(main, ".git"), before)
	if exists(filepath.Join(main, "HOOK_RAN")) {
		t.Fatal("the person's hook ran for a commit in the copy")
	}
	noPathOut(t, s.Dir, main, wt)

	fixture(t, s.Dir, map[string]string{"b.txt": "b1\n"})
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	if _, err := applyIn(t, s, wt, Base, "t1"); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(wt, "b.txt")) != "b1\n" || read(t, filepath.Join(wt, "turn.txt")) != "turn\n" {
		t.Fatal("the turn's files did not reach the worktree")
	}
	if read(t, filepath.Join(wt, ".git")) != wtGitFile {
		t.Fatal("Apply changed the worktree's .git file")
	}
	sameTree(t, "the person's repo after Apply", filepath.Join(main, ".git"), before)
}

// A copy of a submodule (a folder whose .git names ../.git/modules/x) gets
// the same: its own repo, the submodule's state, nothing that leads out.
func TestCopyOfASubmoduleHasItsOwnRepo(t *testing.T) {
	lib := t.TempDir()
	commitIn(t, lib, map[string]string{"lib.go": "package lib\n"})
	super := t.TempDir()
	commitIn(t, super, map[string]string{"main.go": "package main\n"})
	gitDo(t, super, "submodule", "add", "-q", lib, "sub")
	gitDo(t, super, "commit", "-qm", "sub")
	sub := filepath.Join(super, "sub")
	if fi, err := os.Lstat(filepath.Join(sub, ".git")); err != nil || fi.IsDir() {
		t.Fatalf("the submodule's .git is not a file: %v", err)
	}
	fixture(t, sub, map[string]string{"lib.go": "package lib // changed\n", "extra.go": "package lib\n"})
	want := copyGit(t, sub, "status", "--porcelain")
	head := copyGit(t, sub, "rev-parse", "HEAD")
	b, s := open(t, Copy, sub)
	if got := copyGit(t, s.Dir, "rev-parse", "HEAD"); got != head {
		t.Fatalf("HEAD %s, want %s", got, head)
	}
	if got := copyGit(t, s.Dir, "status", "--porcelain"); got != want {
		t.Fatalf("status in the copy:\n%s\nwant:\n%s", got, want)
	}
	noPathOut(t, s.Dir, super, lib)
	before := stateUnder(t, filepath.Join(super, ".git"))
	libBefore := stateUnder(t, filepath.Join(lib, ".git"))
	gitInCopy(t, s.Dir)
	sameTree(t, "the superproject's repo", filepath.Join(super, ".git"), before)
	sameTree(t, "the submodule's origin", filepath.Join(lib, ".git"), libBefore)
	noPathOut(t, s.Dir, super, lib)
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	subGit := read(t, filepath.Join(sub, ".git"))
	if _, err := applyIn(t, s, sub, Base, "t1"); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(sub, "turn.txt")) != "turn\n" || read(t, filepath.Join(sub, ".git")) != subGit {
		t.Fatal("Apply did not write the turn's file only")
	}
	sameTree(t, "the superproject's repo after Apply", filepath.Join(super, ".git"), before)
}

// A fork of a copy of a worktree has the source copy's repo as it is, a
// clone of it, with nothing that leads to the person's repo or the source's.
func TestForkOfAWorktreeCopyHasItsOwnRepo(t *testing.T) { forkWorktreeOwnRepo(t, Copy) }

// forkWorktreeOwnRepo is TestForkOfAWorktreeCopyHasItsOwnRepo from a source
// on the backend named. A fork is a copy.
func forkWorktreeOwnRepo(t *testing.T, backend string) {
	main, wt := worktreeOf(t)
	sb, src := open(t, backend, wt)
	b, _ := Get(Copy)
	fixture(t, src.Dir, map[string]string{"c.txt": "c\n"})
	want := copyGit(t, src.Dir, "status", "--porcelain")
	if _, err := sb.Checkpoint(src, "t1"); err != nil {
		t.Fatal(err)
	}
	fork, err := b.Open(Request{ID: "job_2", Workdir: src.Workdir, From: src, FromCheckpoint: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close(fork) })
	if got := copyGit(t, fork.Dir, "rev-parse", "--abbrev-ref", "HEAD"); got != "feature" {
		t.Fatalf("branch %q, want feature", got)
	}
	if got := copyGit(t, fork.Dir, "status", "--porcelain"); got != want {
		t.Fatalf("status in the fork:\n%s\nwant:\n%s", got, want)
	}
	noPathOut(t, fork.Dir, main, wt, src.Dir)
	before := stateUnder(t, filepath.Join(main, ".git"))
	srcBefore := stateUnder(t, filepath.Join(src.Dir, ".git"))
	gitInCopy(t, fork.Dir)
	sameTree(t, "the person's repo", filepath.Join(main, ".git"), before)
	sameTree(t, "the source copy's repo", filepath.Join(src.Dir, ".git"), srcBefore)
}

// A copy of several folders: a worktree among them gets its own repo too.
func TestPlacesWorktreeHasItsOwnRepo(t *testing.T) {
	main, wt := worktreeOf(t)
	other := t.TempDir()
	fixture(t, other, map[string]string{"o.txt": "o\n"})
	b, _ := Get(Copy)
	s, err := b.Open(Request{ID: "job_1", Workdir: filepath.Join(t.TempDir(), "w"),
		Places: []Place{{Name: "wt", Folder: wt, Ref: "r1"}, {Name: "other", Folder: other, Ref: "r2"}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close(s) })
	dir := filepath.Join(s.Dir, "wt")
	if got := copyGit(t, dir, "rev-parse", "--abbrev-ref", "HEAD"); got != "feature" {
		t.Fatalf("branch %q, want feature", got)
	}
	noPathOut(t, dir, main, wt)
}

// A repo that borrows objects from another store (alternates) gets no repo
// in the copy: its objects cannot be had without a link out.
func TestWorktreeWithAlternatesGetsNoRepo(t *testing.T) {
	_, wt := worktreeOf(t)
	common := commonDir(gitDirOf(wt))
	fixture(t, common, map[string]string{"objects/info/alternates": t.TempDir() + "\n"})
	_, s := open(t, Copy, wt)
	if exists(filepath.Join(s.Dir, ".git")) {
		t.Fatal("a repo was made from one with alternates")
	}
}

// A worktree's own config (config.worktree, with extensions.worktreeConfig)
// wins over the repo's, as git reads it: core.fileMode=false set there makes
// a changed mode no change, in the copy as in the worktree (CodeRabbit, on
// review of this change: the copy read the common config only).
func TestCopyOfAWorktreeTakesItsOwnConfig(t *testing.T) {
	main, wt := worktreeOf(t)
	gitDo(t, main, "config", "extensions.worktreeConfig", "true")
	gitDo(t, wt, "config", "--worktree", "core.fileMode", "false")
	if err := os.Chmod(filepath.Join(wt, "b.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	want := copyGit(t, wt, "status", "--porcelain")
	if strings.Contains(want, "b.txt") {
		t.Fatalf("git in the worktree sees the mode: %s", want)
	}
	_, s := open(t, Copy, wt)
	if got := copyGit(t, s.Dir, "status", "--porcelain"); got != want {
		t.Fatalf("status in the copy:\n%s\nwant:\n%s", got, want)
	}
	noPathOut(t, s.Dir, main, wt)
}

// Fable review, P1: an object store that is a link, or holds one (objects or
// objects/pack moved to another disk), was cloned as a link, and a commit in
// the copy landed in the person's store. Such a repo gets no repo in the copy.
func TestWorktreeWithLinkedObjectsGetsNoRepo(t *testing.T) {
	for _, linked := range []string{"objects", filepath.Join("objects", "pack")} {
		t.Run(filepath.Base(linked), func(t *testing.T) {
			main, wt := worktreeOf(t)
			at := filepath.Join(main, ".git", linked)
			moved := filepath.Join(t.TempDir(), "moved")
			if err := os.Rename(at, moved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(moved, at); err != nil {
				t.Fatal(err)
			}
			before := stateUnder(t, moved)
			_, s := open(t, Copy, wt)
			if exists(filepath.Join(s.Dir, ".git")) {
				t.Fatal("a repo was made from a store with a link in it")
			}
			if err := exec.Command("git", "-C", s.Dir, "-c", "user.name=t", "-c", "user.email=t@t",
				"commit", "--allow-empty", "-qm", "x").Run(); err == nil {
				t.Fatal("a commit worked in the copy")
			}
			sameTree(t, "the person's objects", moved, before)
		})
	}
}

// Fable review, P2: a repo git cannot read whole (here a branch naming a
// missing object) failed the copy's Open; on main it opened. It opens, with
// no repo.
func TestWorktreeGitCannotReadOpensWithNoRepo(t *testing.T) {
	main, wt := worktreeOf(t)
	fixture(t, main, map[string]string{".git/refs/heads/broken": strings.Repeat("1", 40) + "\n"})
	_, s := open(t, Copy, wt)
	if exists(filepath.Join(s.Dir, ".git")) {
		t.Fatal("a repo was made from one git cannot read")
	}
	if read(t, filepath.Join(s.Dir, "a.txt")) != "a1\n" {
		t.Fatal("the copy does not hold the folder's files")
	}
}

// Fable review, P2: a worktree with a submodule checked out keeps, in the
// copy, the submodule's .git file naming ../../main/.git/worktrees/wt/modules,
// a path out that git status at the copy's top followed (and failed on). The
// submodule gets a repo of its own, as the top does.
func TestWorktreeWithASubmoduleHasOwnRepos(t *testing.T) {
	main, wt, lib := worktreeWithSubmodule(t)
	want := copyGit(t, wt, "status", "--porcelain")
	wantSub := copyGit(t, filepath.Join(wt, "sub"), "status", "--porcelain")
	b, s := open(t, Copy, wt)
	if got := copyGit(t, s.Dir, "status", "--porcelain"); got != want {
		t.Fatalf("status in the copy:\n%s\nwant:\n%s", got, want)
	}
	if got := copyGit(t, filepath.Join(s.Dir, "sub"), "status", "--porcelain"); got != wantSub {
		t.Fatalf("status in the copy's submodule:\n%s\nwant:\n%s", got, wantSub)
	}
	noPathOut(t, s.Dir, main, wt, lib)
	noPathOut(t, filepath.Join(s.Dir, "sub"), main, wt, lib)
	before := stateUnder(t, filepath.Join(main, ".git"))
	gitInCopy(t, filepath.Join(s.Dir, "sub"))
	sameTree(t, "the person's repo", filepath.Join(main, ".git"), before)
	submoduleApplies(t, b, s, wt)
}

// submoduleApplies checkpoints a turn that committed in the copy's
// submodule, and applies it into the worktree wt: the turn's file reaches
// wt/sub, no path under any .git is in the changeset, and the submodule's
// .git file in wt is as it was.
func submoduleApplies(t *testing.T, b Backend, s *Space, wt string) {
	t.Helper()
	subGit := read(t, filepath.Join(wt, "sub", ".git"))
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	for _, p := range changesetNames(t, s, "t1") {
		for _, part := range strings.Split(p, "/") {
			if isDotGit(part) {
				t.Fatalf("the changeset holds %s", p)
			}
		}
	}
	if _, err := applyIn(t, s, wt, Base, "t1"); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(wt, "sub", "turn.txt")) != "turn\n" {
		t.Fatal("the turn's file did not reach the submodule")
	}
	if read(t, filepath.Join(wt, "sub", ".git")) != subGit {
		t.Fatal("Apply changed the submodule's .git file")
	}
}

// worktreeWithSubmodule is a repo with a submodule, and a worktree of it on
// branch feature with the submodule checked out and changed. It answers the
// repo, the worktree and the submodule's origin.
func worktreeWithSubmodule(t *testing.T) (string, string, string) {
	t.Helper()
	lib := t.TempDir()
	commitIn(t, lib, map[string]string{"lib.go": "package lib\n"})
	main := t.TempDir()
	commitIn(t, main, map[string]string{"main.go": "package main\n"})
	gitDo(t, main, "submodule", "add", "-q", lib, "sub")
	gitDo(t, main, "commit", "-qm", "sub")
	wt := filepath.Join(t.TempDir(), "wt")
	gitDo(t, main, "worktree", "add", "-q", "-b", "feature", wt)
	gitDo(t, wt, "submodule", "update", "-q", "--init")
	fixture(t, filepath.Join(wt, "sub"), map[string]string{"lib.go": "package lib // changed\n"})
	return main, wt, lib
}
