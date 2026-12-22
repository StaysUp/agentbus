package isolation

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// forkOfRepo makes a repo at the top of a copy, with the config files a turn
// wrote there (files, by name in .git), and forks it: the fork's own repo is
// built from them (ownGit). It answers the fork's top.
func forkOfRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "a"})
	b, s := open(t, Copy, src)
	if out, err := exec.Command("git", "-C", s.Dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	in := map[string]string{}
	for name, text := range files {
		in[filepath.Join(".git", name)] = text
	}
	fixture(t, s.Dir, in)
	cp, err := b.Checkpoint(s, "t1")
	if err != nil {
		t.Fatal(err)
	}
	fork, err := b.Open(Request{ID: "job_2", Workdir: s.Workdir, From: s, FromCheckpoint: cp.Name})
	if err != nil {
		t.Fatalf("fork: %v", err)
	}
	t.Cleanup(func() { b.Close(fork) })
	return fork.Dir
}

// forkConfig is what git reads for key in the repo at dir, as type.
func forkConfig(t *testing.T, dir, typ, key string) string {
	t.Helper()
	args := []string{"--git-dir=" + filepath.Join(dir, ".git"), "config"}
	if typ != "" {
		args = append(args, "--type="+typ)
	}
	args = append(args, "--get", key)
	cmd := exec.Command("git", args...)
	cmd.Env = sealedGitEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Logf("%s", out)
		t.Fatalf("git config %s in the fork: %v", key, err)
	}
	return strings.TrimSpace(string(out))
}

// A key a turn wrote with no "=" is git's true, and the fork's repo reads it
// as true too, never as an empty value, which git reads as false.
func TestForkKeepsABareKeyTrue(t *testing.T) {
	dir := forkOfRepo(t, map[string]string{
		"config": "[core]\n\trepositoryformatversion = 0\n\tfilemode\n\tsymlinks\n",
	})
	for _, k := range []string{"core.filemode", "core.symlinks"} {
		if got := forkConfig(t, dir, "bool", k); got != "true" {
			t.Errorf("%s in the fork is %q, want true", k, got)
		}
	}
}

// A repo with extensions.worktreeConfig keeps settings in config.worktree,
// over its config: the fork reads them as the repo did.
func TestForkKeepsWorktreeConfig(t *testing.T) {
	dir := forkOfRepo(t, map[string]string{
		"config":          "[core]\n\trepositoryformatversion = 1\n[extensions]\n\tworktreeConfig = true\n[user]\n\tname = main\n",
		"config.worktree": "[user]\n\tname = wt\n\temail = wt@example.com\n",
	})
	if got := forkConfig(t, dir, "", "user.name"); got != "wt" {
		t.Errorf("user.name in the fork is %q, want the worktree's", got)
	}
	if got := forkConfig(t, dir, "", "user.email"); got != "wt@example.com" {
		t.Errorf("user.email in the fork is %q, want the worktree's", got)
	}
}

// A config.worktree git ignores (extensions.worktreeConfig off) is not read,
// so what it holds, even text git could not parse, leaves the fork its repo.
func TestForkIgnoresAnUnusedWorktreeConfig(t *testing.T) {
	dir := forkOfRepo(t, map[string]string{
		"config":          "[core]\n\trepositoryformatversion = 0\n[user]\n\tname = main\n",
		"config.worktree": "[user\n\tname = = broken\n",
	})
	if got := forkConfig(t, dir, "", "user.name"); got != "main" {
		t.Errorf("user.name in the fork is %q, want the config's", got)
	}
}

// A bare user.name or user.email is a string key: it stays bare, as git
// reads it, never the word true.
func TestForkKeepsABareStringKey(t *testing.T) {
	dir := forkOfRepo(t, map[string]string{
		"config": "[core]\n\trepositoryformatversion = 0\n[user]\n\tname\n\temail\n",
	})
	for _, k := range []string{"user.name", "user.email"} {
		cmd := exec.Command("git", "--git-dir="+filepath.Join(dir, ".git"), "config", "--get", k)
		cmd.Env = sealedGitEnv()
		out, _ := cmd.Output()
		if strings.TrimSpace(string(out)) == "true" {
			t.Errorf("%s in the fork is the word true", k)
		}
	}
}

// A core.excludesFile a turn pointed at a named pipe in its copy is never
// opened: opening a pipe waits for a writer, which would hold the fork's
// open for as long as nobody writes. ownGit builds the fork's repo without
// it. On a reader that opens the pipe, this test waits until the test
// binary's -timeout ends it.
func TestOwnGitSkipsAPipeAsExcludesFile(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if err := unix.Mkfifo(filepath.Join(dir, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "--git-dir="+filepath.Join(dir, ".git"), "config", "core.excludesFile", "pipe")
	cmd.Env = sealedGitEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git config: %v %s", err, out)
	}
	if err := ownGit(context.Background(), dir, "", t.TempDir()); err != nil {
		t.Fatalf("ownGit: %v", err)
	}
	if fi, err := os.Lstat(filepath.Join(dir, ".git")); err != nil || !fi.IsDir() {
		t.Fatalf("the fork's .git: %v", err)
	}
}
