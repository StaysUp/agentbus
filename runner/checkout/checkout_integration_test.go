//go:build integration

package checkout

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/staysup/agentbus/testwait"
)

func command(dir string, args ...string) *exec.Cmd {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_ATTR_NOSYSTEM=1"}
	return cmd
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := command(dir, args...).Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, dir, file, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func repository(t *testing.T, format string) (repo, first, second string) {
	t.Helper()
	repo = t.TempDir()
	git(t, repo, "init", "--template=", "--object-format="+format)
	write(t, repo, ".gitattributes", "value filter=local\n")
	commit := func(value string) string {
		write(t, repo, "value", value)
		git(t, repo, "add", ".")
		git(t, repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", value)
		return git(t, repo, "rev-parse", "HEAD")
	}
	first, second = commit("one"), commit("two")
	if format == "sha1" {
		git(t, repo, "repack", "-ad")
	}
	write(t, repo, "value", "uncommitted")
	write(t, repo, "private", "untracked")
	git(t, repo, "config", "filter.local.required", "true")
	git(t, repo, "replace", first, second)
	return repo, first, second
}

func checkFile(t *testing.T, dir, file, want string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil || string(b) != want {
		t.Errorf("%s: got %q, %v, want %q", file, b, err, want)
	}
}

func TestTwoReviews(t *testing.T) {
	repo, first, second := repository(t, "sha1")
	parent := t.TempDir()
	// A caller in another checkout must not redirect any git command.
	t.Setenv("GIT_DIR", filepath.Join(repo, ".git"))
	t.Setenv("GIT_WORK_TREE", repo)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(repo, ".git", "index"))
	type review struct {
		id, other, want string
		dir             string
		remove          func() error
		err             error
	}
	reviews := []*review{{id: first, other: second, want: "one"}, {id: second, other: first, want: "two"}}
	var wg sync.WaitGroup
	for _, r := range reviews {
		wg.Go(func() {
			r.dir, r.remove, r.err = New(t.Context(), parent, repo, r.id)
		})
	}
	wg.Wait()
	for _, r := range reviews {
		if r.err != nil {
			t.Fatal(r.err)
		}
		checkFile(t, r.dir, "value", r.want)
		if git(t, r.dir, "rev-parse", "HEAD") != r.id || git(t, r.dir, "status", "--porcelain") != "" {
			t.Error("not a clean checkout of the requested commit")
		}
		if command(r.dir, "cat-file", "-e", r.other).Run() == nil || git(t, r.dir, "remote") != "" {
			t.Error("another commit or source remote is visible")
		}
		if _, err := os.Stat(filepath.Join(r.dir, "private")); !errors.Is(err, os.ErrNotExist) {
			t.Error("untracked file visible")
		}
	}
	if err := reviews[1].remove(); err != nil {
		t.Fatal(err)
	}
	checkFile(t, reviews[0].dir, "value", "one")
	if err := reviews[0].remove(); err != nil {
		t.Fatal(err)
	}
	empty(t, parent)
	checkFile(t, repo, "value", "uncommitted")
	checkFile(t, repo, "private", "untracked")
	if git(t, repo, "rev-parse", "HEAD") != second || git(t, repo, "show", ":value") != "two" {
		t.Error("source HEAD or index changed")
	}
}

func empty(t *testing.T, parent string) {
	t.Helper()
	if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
		t.Fatalf("left a checkout behind: %v %v", entries, err)
	}
}

func TestRefusalsAndCancellation(t *testing.T) {
	repo, id, _ := repository(t, "sha1")
	parent := t.TempDir()
	for _, bad := range []string{"HEAD", id[:12], id + "^", "--help", strings.Repeat("0", 40), git(t, repo, "rev-parse", ":value")} {
		if dir, _, err := New(t.Context(), parent, repo, bad); err == nil || dir != "" {
			t.Errorf("accepted %q", bad)
		}
		empty(t, parent)
	}
	if _, _, err := New(t.Context(), repo, repo, id); err == nil {
		t.Error("allowed a checkout inside its source")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := New(ctx, parent, repo, id); !errors.Is(err, context.Canceled) {
		t.Errorf("expected cancellation, got %v", err)
	}
	empty(t, parent)
}

func TestProjectConfig(t *testing.T) {
	t.Parallel()
	repo, parent := t.TempDir(), t.TempDir()
	git(t, repo, "init", "--template=")
	if err := os.Mkdir(filepath.Join(repo, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	commit := func(name string) string {
		write(t, repo, ".codex/"+name, "private")
		git(t, repo, "add", ".")
		git(t, repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-m", name)
		return git(t, repo, "rev-parse", "HEAD")
	}
	first, second := commit("README"), commit("config.toml")
	p := Project{ConfigDir: ".codex"}
	for _, id := range []string{first, second, first} {
		_, remove, err := p.New(t.Context(), parent, repo, id)
		if err != nil {
			t.Fatal(err)
		}
		if err := remove(); err != nil || p.MayOverride != (id == second) {
			t.Fatalf("commit %s: config %v, cleanup %v", id, p.MayOverride, err)
		}
	}
	// A symlink blob instead of the config directory must not be followed.
	blob := git(t, repo, "rev-parse", "HEAD:.codex/README")
	git(t, repo, "rm", "-r", "--cached", ".codex")
	git(t, repo, "update-index", "--add", "--cacheinfo", "120000,"+blob+",.codex")
	tree := git(t, repo, "write-tree")
	if !projectConfig(func(args ...string) *exec.Cmd { return command(repo, args...) }, tree, ".codex") {
		t.Fatal("treated a link as a missing config")
	}
}

func TestSetupCleanupFailure(t *testing.T) {
	t.Parallel()
	for _, cause := range []error{context.Canceled, errors.New("missing commit")} {
		calls := 0
		dir, cleanup, err := finish("/private/checkout", cause, func(path string) error {
			calls++
			return &os.PathError{Op: "remove", Path: path, Err: os.ErrPermission}
		})
		if calls != 1 || dir != "" || cleanup != nil || !errors.Is(err, cause) || !errors.Is(err, ErrCleanup) || strings.Contains(err.Error(), "/private") {
			t.Errorf("lost failure or exposed path: %d calls, dir %q, err %v", calls, dir, err)
		}
	}
}

func TestCancelWhileGitRuns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell in place of Git")
	}
	repo, id, _ := repository(t, "sha1")
	parent, bin := t.TempDir(), t.TempDir()
	// Stop in the first git command until cancellation kills it. Observe
	// the marker instead of racing a real checkout with a timer.
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\n: > started\nkill -STOP $$\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, _, err := New(ctx, parent, repo, id)
		done <- err
	}()
	testwait.Until(t, "git running", func() bool {
		select {
		case err := <-done:
			t.Fatalf("checkout finished before cancellation: %v", err)
		default:
		}
		entries, err := os.ReadDir(parent)
		if err != nil || len(entries) != 1 {
			return false
		}
		_, err = os.Stat(filepath.Join(parent, entries[0].Name(), "started"))
		return err == nil
	})
	cancel()
	if err := testwait.Recv(t, "git stopped", done); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	empty(t, parent)
	checkFile(t, repo, "value", "uncommitted")
}

func TestSHA256(t *testing.T) {
	repo, _, id := repository(t, "sha256")
	parent := t.TempDir()
	dir, remove, err := New(t.Context(), parent, repo, id)
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, dir, "value", "two")
	if git(t, dir, "rev-parse", "HEAD") != id {
		t.Error("wrong SHA-256 commit")
	}
	if err := remove(); err != nil {
		t.Fatal(err)
	}
	empty(t, parent)
}
