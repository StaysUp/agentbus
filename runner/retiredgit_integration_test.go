//go:build integration

package runner

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
)

// oldWorktree is a workspace's copy as the git worktree method left it
// before it retired in 0.6.12: a detached worktree of repo at <workdir>/<ws>
// and its record at <workdir>/.isolation/<ws>/space.json, written in the
// shape that version stored.
func oldWorktree(t *testing.T, repo, workdir, ws string) string {
	t.Helper()
	root := filepath.Join(workdir, ws)
	if err := os.MkdirAll(workdir, 0o700); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "worktree", "add", "-q", "--detach", root, "HEAD")
	head, err := gitOutput(repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	rec, _ := json.Marshal(map[string]any{"id": ws, "backend": "git", "root": root, "dir": root, "repo": repo,
		"base": strings.TrimSpace(head)})
	state := filepath.Join(workdir, ".isolation", ws)
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "space.json"), rec, 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

// A workspace whose copy the retired git worktree method made keeps its work
// and can still be closed, but no turn runs in it, no copy is made from it,
// and a discard or an update is refused as it always was. A first job that
// names a repo and a base, as only a job stored before 0.6.12 can, is refused
// before anything is made.
func TestRetiredWorktreeWorkspace(t *testing.T) {
	repo := t.TempDir()
	mustGit(t, repo, "init", "-q", "-b", "main")
	write(t, filepath.Join(repo, "app.txt"), "v1\n")
	mustGit(t, repo, "add", ".")
	mustGit(t, repo, "commit", "-q", "-m", "one")
	control := &settings.RunnerSettings{Permissions: settings.DefaultPolicy(), PermissionsVersion: "v1",
		Instructions: settings.DefaultInstructions}
	const ws = "ws_0123456789abcdef"
	workdir := filepath.Join(t.TempDir(), "copies")
	root := oldWorktree(t, repo, workdir, ws)
	write(t, filepath.Join(root, "work.txt"), "the session's work\n")
	r := &Runner{cfg: Config{Workdir: workdir, Logf: t.Logf}}
	kept := func() {
		t.Helper()
		if b, err := os.ReadFile(filepath.Join(root, "work.txt")); err != nil || string(b) != "the session's work\n" {
			t.Fatalf("the worktree's work: %q %v", b, err)
		}
	}

	// Each shape an older version stored: by its space, by its folder with no
	// space (a worktree made before records), and either with the source
	// folder named on the job, as control stamps a continuation.
	src := repo
	for _, tc := range []struct {
		w      queue.Workspace
		folder string
	}{
		{queue.Workspace{Kind: queue.WorkspaceWorktree, Space: ws}, ""},
		{queue.Workspace{Kind: queue.WorkspaceWorktree, Folder: root}, ""},
		{queue.Workspace{Kind: queue.WorkspaceWorktree, Space: ws}, src},
		{queue.Workspace{Kind: queue.WorkspaceWorktree, Folder: root}, src},
	} {
		w := tc.w
		at := &attempt{settings: control, job: queue.Job{ID: "j1", Kind: queue.KindTurn,
			Spec: queue.Spec{Harness: "claude", Prompt: "hi", Workspace: ws, Folder: tc.folder, Isolate: tc.folder != ""}, Workspace: &w}}
		res := r.prepare(context.Background(), at)
		if res == nil || res.Refused != isolation.ErrRetired.Error() {
			t.Fatalf("a turn in %+v: %+v, want it refused as retired", w, res)
		}
		if at.space != nil || at.ws != nil || at.folder != "" {
			t.Fatalf("a refused turn holds a place: %+v %+v %q", at.space, at.ws, at.folder)
		}
		if entries, _ := os.ReadDir(workdir); len(entries) != 2 {
			t.Fatalf("the workdir holds %d entries, want the worktree and its record only", len(entries))
		}
		kept()
	}

	fork := &attempt{settings: control, job: queue.Job{ID: "j2", Kind: queue.KindTurn,
		Spec: queue.Spec{Harness: "claude", Prompt: "hi", Workspace: "ws_00000000000000f1", Isolate: true,
			Fork: &queue.Fork{Workspace: ids.WorkspaceID(ws), Checkpoint: isolation.Base}}}}
	if res := r.prepare(context.Background(), fork); res == nil || !strings.Contains(res.Refused, "git worktree") {
		t.Fatalf("a fork of it: %+v, want it refused", res)
	}
	if _, err := os.Stat(filepath.Join(workdir, "ws_00000000000000f1")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the refused fork left a copy: %v", err)
	}

	for _, tc := range []struct {
		kind string
		want error
		run  func(*attempt) queue.Finish
	}{
		{queue.KindDiscard, isolation.ErrNoRestore, r.discardWork},
		{queue.KindUpdate, isolation.ErrNoUpdate, func(at *attempt) queue.Finish { return r.updateWork(context.Background(), at) }},
	} {
		at := &attempt{settings: control, job: queue.Job{ID: "j3", Kind: tc.kind, Spec: queue.Spec{Workspace: ws},
			Workspace: &queue.Workspace{Kind: queue.WorkspaceWorktree, Space: ws}}}
		f := tc.run(at)
		var res queue.Result
		_ = json.Unmarshal(f.Result, &res)
		if f.Status != queue.Failed || res.Refused != tc.want.Error() || res.Status != 400 {
			t.Fatalf("%s: %+v %s, want %q", tc.kind, f, f.Result, tc.want)
		}
		kept()
	}

	first := &attempt{settings: control, job: queue.Job{ID: "j4", Kind: queue.KindTurn,
		Spec: queue.Spec{Harness: "claude", Prompt: "hi", Repo: repo, Base: "main", Workspace: "ws_00000000000000f2"}}}
	if res := r.prepare(context.Background(), first); res == nil || res.Refused != worktreeRetired {
		t.Fatalf("a first job naming a repo: %+v, want it refused", res)
	}
	if _, err := os.Stat(filepath.Join(workdir, "ws_00000000000000f2")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the refused first job made a copy: %v", err)
	}

	if err := r.remove(queue.Workspace{Kind: queue.WorkspaceWorktree, Space: ws}, keyOf(t, ws)); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the worktree after close: %v", err)
	}
	if list, _ := gitOutput(repo, "worktree", "list", "--porcelain"); strings.Count(list, "worktree ") != 1 {
		t.Fatalf("the repo still lists the worktree:\n%s", list)
	}
}

// gitOutput is git's stdout in dir.
func gitOutput(dir string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	return string(out), err
}
