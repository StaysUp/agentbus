//go:build integration

package isolation

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := gitCmd(append([]string{"-C", dir}, args...)...)
	cmd.Env = append(cmd.Env, "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return string(out)
}

// repo is a git repo with sub/ committed, then uncommitted edits: a changed
// tracked file, a removed one, an untracked one and an ignored one.
func repo(t *testing.T) string {
	t.Helper()
	r := t.TempDir()
	gitRun(t, r, "init", "-q")
	fixture(t, r, map[string]string{".gitignore": "*.log\n", "sub/a.txt": "a1", "sub/gone.txt": "g", "sub/keep.txt": "k", "top.txt": "t"})
	gitRun(t, r, "add", ".")
	gitRun(t, r, "commit", "-q", "-m", "one")
	fixture(t, r, map[string]string{"sub/a.txt": "a-uncommitted", "sub/untracked.txt": "u", "sub/build.log": "ignored"})
	os.Remove(filepath.Join(r, "sub", "gone.txt"))
	return r
}

// A worktree the retired git method made is still loaded, never used: it
// is Retired, no backend of its name is registered, no copy is made from it,
// and Close removes it from the person's repo as that method did, leaving
// the repo's own files and commits as they were.
func TestRetiredGitWorktreeCloses(t *testing.T) {
	r := repo(t)
	head := strings.TrimSpace(gitRun(t, r, "rev-parse", "HEAD"))
	w := filepath.Join(t.TempDir(), "w")
	root := filepath.Join(w, "job_1")
	if err := os.MkdirAll(w, 0o700); err != nil {
		t.Fatal(err)
	}
	gitRun(t, r, "worktree", "add", "--detach", root, head)
	old := &Space{ID: "job_1", Backend: RetiredGit, Root: root, Dir: filepath.Join(root, "sub"), Repo: r, Base: head, Workdir: w}
	if err := old.save(); err != nil {
		t.Fatal(err)
	}
	s, err := LoadID(w, "job_1")
	if err != nil || !Retired(s) || s.Repo != r {
		t.Fatalf("load %+v %v", s, err)
	}
	if _, ok := Get(s.Backend); ok {
		t.Fatal("a backend is registered for the retired git method")
	}
	_, err = copyBackend{}.Open(Request{ID: "job_2", Workdir: w, From: s, FromCheckpoint: Base})
	var rf *Refusal
	if !errors.As(err, &rf) || !strings.Contains(rf.Msg, "git worktree") {
		t.Fatalf("a copy made from a retired worktree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(w, "job_2")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the refused copy left a folder: %v", err)
	}
	if err := Close(s); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gitRun(t, r, "worktree", "list"), root) {
		t.Fatal("the worktree is still listed")
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("worktree left: %v", err)
	}
	if _, err := LoadID(w, "job_1"); !errors.Is(err, ErrNoSpace) {
		t.Fatalf("its record after close: %v", err)
	}
	if read(t, filepath.Join(r, "sub", "a.txt")) != "a-uncommitted" || strings.TrimSpace(gitRun(t, r, "rev-parse", "HEAD")) != head {
		t.Fatal("closing the worktree changed the person's repo")
	}
}

// The copy backend in a repo: the copy has everything, the ignored file and
// a .git of its own, so git works there and a commit stays there.
func TestCopyOfARepo(t *testing.T) {
	r := repo(t)
	b, s := open(t, Copy, r)
	if read(t, filepath.Join(s.Dir, "sub", "build.log")) != "ignored" || read(t, filepath.Join(s.Dir, "sub", "a.txt")) != "a-uncommitted" {
		t.Fatal("the copy is not the folder as it is")
	}
	before := gitRun(t, r, "rev-parse", "HEAD")
	fixture(t, s.Dir, map[string]string{"top.txt": "t2"})
	gitRun(t, s.Dir, "commit", "-q", "-am", "in the copy")
	if gitRun(t, r, "rev-parse", "HEAD") != before {
		t.Fatal("a commit in the copy reached the repo")
	}
	end, _ := b.Checkpoint(s, "t1")
	c, _ := b.Diff(s, Base, end.Name)
	if c.Kind != "snapshot" || c.Count != 1 || c.Files[0].Path != "top.txt" {
		t.Fatalf("diff %+v", c)
	}
	b.Close(s)
}

// AgentBus picks the backend: copy on macOS, overlay first on Linux.
func TestPick(t *testing.T) {
	want := Copy
	if runtime.GOOS == "linux" {
		want = Overlay
	}
	if got := Pick().Name(); got != want {
		t.Errorf("Pick() = %q, want %q", got, want)
	}
	if names := Names(); strings.Join(names, ",") != "copy,overlay" {
		t.Errorf("the backends are %v, want copy and overlay", names)
	}
}

// .git is never part of a checkpoint: a commit in a copy that changes no
// file of the work is no change.
func TestFastBackendsLeaveGitOut(t *testing.T) {
	for _, name := range fast(t) {
		t.Run(name, func(t *testing.T) {
			r := repo(t)
			b, s := open(t, name, r)
			gitRun(t, s.Dir, "commit", "-q", "--allow-empty", "-m", "two")
			end, _ := b.Checkpoint(s, "t1")
			c, err := b.Diff(s, Base, end.Name)
			if err != nil || end.Name != Base || c.Count != 0 {
				t.Fatalf("diff %+v %v", c, err)
			}
			Close(s)
		})
	}
}

// A copy's private git repo, and its restore, never touch the person's own git
// repo: no refs, worktrees, reflog or local config are added to it.
func TestDiscardLeavesThePersonsRepo(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on PATH")
	}
	r := repo(t)
	state := func() string {
		run := func(args ...string) string {
			cmd := exec.Command(git, append([]string{"-C", r}, args...)...)
			cmd.Env = testGitEnv()
			out, _ := cmd.Output()
			return string(out)
		}
		return run("for-each-ref") + "\x00" + run("worktree", "list", "--porcelain") + "\x00" +
			run("reflog", "--all") + "\x00" + run("config", "--local", "-l")
	}
	before := state()

	b, s := open(t, Copy, r)
	fixture(t, s.Dir, map[string]string{"top.txt": "changed", "extra.txt": "e"})
	os.Remove(filepath.Join(s.Dir, "sub", "keep.txt"))
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	if err := b.RestoreTo(s, Base); err != nil {
		t.Fatal(err)
	}
	if err := Close(s); err != nil {
		t.Fatal(err)
	}

	if after := state(); after != before {
		t.Fatalf("the private git touched the person's repo:\nbefore:\n%q\nafter:\n%q", before, after)
	}
}

func TestOnlyGitRunsGit(t *testing.T) {
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on PATH")
	}
	r := repo(t)
	bin := t.TempDir()
	mark := filepath.Join(t.TempDir(), "ran")
	// A git that records each call and then runs the real git: the copy's private
	// repo works, and the record shows every git AgentBus ran. The copy backend's
	// private checkpoints run git.
	if err := os.WriteFile(filepath.Join(bin, "git"),
		[]byte("#!/bin/sh\necho \"$(pwd -P)|$@\" >> "+mark+"\nexec "+realGit+" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, name := range fast(t) {
		t.Run(name, func(t *testing.T) {
			b, s := open(t, name, r)
			fixture(t, s.Dir, map[string]string{"top.txt": "t2", "new.txt": "n"})
			end, err := b.Checkpoint(s, "t1")
			if err != nil {
				t.Fatal(err)
			}
			if c, err := b.Diff(s, Base, end.Name); err != nil || c.Count != 2 {
				t.Fatalf("diff %+v %v", c, err)
			}
			if err := Close(s); err != nil {
				t.Fatal(err)
			}
		})
	}
	Pick()
	// Every git AgentBus ran was against a copy's OWN private repo (its --git-dir
	// under .isolation), never a bare git on the person's folder. The one
	// other git is a file's diff (workspace.UnifiedCount): git diff
	// --no-index of two scratch files named a and b, run in a scratch folder
	// of its own (agentbus-diff-*), which reads no repo. Each line is the
	// folder git ran in, then its arguments.
	person, err := filepath.EvalSymlinks(r)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(mark)
	for _, entry := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if entry == "" {
			continue
		}
		cwd, line, _ := strings.Cut(entry, "|")
		if strings.Contains(line, r) || strings.Contains(line, person) || cwd == person || strings.HasPrefix(cwd, person+string(filepath.Separator)) {
			t.Fatalf("git ran on the person's folder: %s", entry)
		}
		if strings.Contains(line, " diff --no-index ") && strings.HasSuffix(line, " -- a b") {
			if !strings.HasPrefix(filepath.Base(cwd), "agentbus-diff-") {
				t.Fatalf("a file's diff ran outside its scratch folder: %s", entry)
			}
			continue
		}
		if !strings.Contains(line, "--git-dir=") || !strings.Contains(line, ".isolation") {
			t.Fatalf("git ran outside a private repo: %s", line)
		}
		if strings.Contains(line, r) {
			t.Fatalf("git ran on the person's folder: %s", line)
		}
	}
}
