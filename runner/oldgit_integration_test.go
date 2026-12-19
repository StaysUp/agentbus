//go:build integration

package runner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/queue"
)

// turnSuffix makes a test's turn ids its own: the process sweep stops every
// process of this user that carries an ended turn's id (proctag), so two
// tests that start real processes under one fixed id, in packages run side
// by side or in two gates on one machine, would stop each other's.
func turnSuffix(t *testing.T) string {
	t.Helper()
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return "-u" + hex.EncodeToString(b)
}

// copyWorld is a repo with a worktree made inside it (.worktrees/x), and a
// copy of it under workdir. It answers a runner of that workdir, the copy,
// and the repo.
func copyWorld(t *testing.T) (*Runner, *isolation.Space, string) {
	t.Helper()
	main := t.TempDir()
	write(t, filepath.Join(main, "a.txt"), "a\n")
	write(t, filepath.Join(main, ".gitignore"), ".worktrees/\n")
	mustGit(t, main, "init", "-q")
	mustGit(t, main, "add", "-A")
	mustGit(t, main, "commit", "-qm", "base")
	mustGit(t, main, "worktree", "add", "-q", "-b", "side", filepath.Join(main, ".worktrees", "x"))
	workdir := filepath.Join(t.TempDir(), "worktrees")
	b, _ := isolation.Get(isolation.Copy)
	s, err := b.Open(isolation.Request{ID: "ws_old", Workdir: workdir, Folder: main})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close(s) })
	srv := httptest.NewServer(&finishes{})
	t.Cleanup(srv.Close)
	r := &Runner{cfg: Config{Queue: srv.URL, Workdir: workdir, Logf: t.Logf}, short: srv.Client(), token: "tok", heartbeat: time.Hour}
	return r, s, main
}

// oldCopyWorld is copyWorld with the copy as a copy made before 0.6.11 holds
// it: the worktree's .git file naming the person's repo, and a record with
// no no_git_below.
func oldCopyWorld(t *testing.T) (*Runner, *isolation.Space, string) {
	t.Helper()
	r, s, main := copyWorld(t)
	workdir := r.cfg.Workdir
	pointer, err := os.ReadFile(filepath.Join(main, ".worktrees", "x", ".git"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(s.Dir, ".worktrees", "x", ".git"), string(pointer))
	rec := isolation.RecordPath(workdir, s.ID)
	raw, err := os.ReadFile(rec)
	if err != nil {
		t.Fatal(err)
	}
	old := strings.Replace(string(raw), `,"no_git_below":true`, "", 1)
	if old == string(raw) {
		t.Fatal("the record holds no no_git_below to remove")
	}
	if err := os.WriteFile(rec, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	return r, s, main
}

func oldAttempt(r *Runner, j queue.Job) *attempt {
	at := &attempt{r: r, job: j, session: "s1", cancel: make(chan struct{}), stale: make(chan struct{})}
	at.a.ID, at.a.Number = "att_1", 1
	return at
}

// Codex review, P1 (2026-12-04): a Direct folder outside the workdir that
// links into an old copy was taken as no copy, so a turn ran in the old
// copy's files. The link is followed, and the old copy is refused.
func TestRemountFollowsALinkIntoAnOldCopy(t *testing.T) {
	r, s, _ := oldCopyWorld(t)
	link := filepath.Join(t.TempDir(), "direct")
	if err := os.Symlink(filepath.Join(s.Dir, ".worktrees", "x"), link); err != nil {
		t.Fatal(err)
	}
	at := oldAttempt(r, queue.Job{ID: "job_1"})
	at.folder = link
	if res := r.useFolder(at); res == nil || res.Refused != copyOldGit {
		t.Fatalf("a Direct turn through a link into the old copy: %+v, want refused", res)
	}
}

// Codex review, P1 (2026-12-04): a command queued before the upgrade, in a
// Copy workspace, loaded the old copy itself and never reached a turn's
// refusal. An old copy runs no job: not a turn in it, not a Direct turn or a
// command naming its folder. It is refused, never repaired.
func TestOldCopyRunsNothing(t *testing.T) {
	u := turnSuffix(t)
	r, s, _ := oldCopyWorld(t)
	at := oldAttempt(r, queue.Job{ID: "job_1"})
	if res := r.remount(at, filepath.Join(s.Dir, ".worktrees", "x")); res == nil || res.Refused != copyOldGit {
		t.Fatalf("a Direct turn in the old copy: %+v, want refused", res)
	}
	b, _ := isolation.Get(isolation.Copy)
	if res := r.isolate(context.Background(), at, b, isolation.Request{ID: s.ID}); res == nil || res.Refused != copyOldGit {
		t.Fatalf("a turn in the old copy: %+v, want refused", res)
	}
	at = oldAttempt(r, queue.Job{ID: "job_2", Kind: queue.KindExec, Turn: "t_2" + u,
		Spec:      queue.Spec{Command: "true"},
		Workspace: &queue.Workspace{Kind: queue.WorkspaceCopy, Space: s.ID}})
	if f, _ := r.execWork(context.Background(), at); f.Status == queue.Finished {
		t.Fatal("a command ran in the old copy")
	}
	if _, err := os.Lstat(filepath.Join(s.Dir, ".worktrees", "x", ".git")); err != nil {
		t.Fatal("the refused old copy lost its .git file")
	}
}

// A later turn of a session in a Copy workspace (the workspace names the
// copy) is refused too in an old copy.
func TestLaterTurnInAnOldCopyRefused(t *testing.T) {
	u := turnSuffix(t)
	r, s, _ := oldCopyWorld(t)
	at := oldAttempt(r, queue.Job{ID: "job_1", Kind: queue.KindTurn, Turn: "t_1" + u,
		Workspace: &queue.Workspace{Kind: queue.WorkspaceCopy, Space: s.ID}})
	if res := r.prepare(context.Background(), at); res == nil || res.Refused != copyOldGit {
		t.Fatalf("a later turn in the old copy: %+v, want refused", res)
	}
}

// skipRoot skips a test that needs a folder its process cannot read: root
// reads one whatever its mode.
func skipRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root reads a folder whatever its mode")
	}
}

// Codex review round 4, P1 5 (2026-12-04): GIT_DIR and GIT_WORK_TREE in the
// runner's environment reached a command, and git there changed the repo
// they named, the person's, from a clean copy. A command's git finds the
// copy's own repo.
func TestCommandIgnoresTheRunnersGitVariables(t *testing.T) {
	u := turnSuffix(t)
	r, s, main := copyWorld(t)
	refs := func() string {
		cmd := exec.Command("git", "-C", main, "for-each-ref")
		cmd.Env = append(os.Environ(), "GIT_DIR="+filepath.Join(main, ".git"))
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	t.Setenv("GIT_DIR", filepath.Join(main, ".git"))
	t.Setenv("GIT_WORK_TREE", main)
	before := refs()
	at := oldAttempt(r, queue.Job{ID: "job_1", Kind: queue.KindExec, Turn: "t_1" + u,
		Spec:      queue.Spec{Command: "git update-ref refs/heads/from-copy HEAD && git rev-parse --git-dir"},
		Workspace: &queue.Workspace{Kind: queue.WorkspaceCopy, Space: s.ID}})
	f, ok := r.execWork(context.Background(), at)
	if !ok {
		t.Fatal("the attempt was taken as stale")
	}
	var res queue.Result
	json.Unmarshal(f.Result, &res)
	if after := refs(); after != before {
		t.Fatalf("a command in the copy changed the person's refs:\n%s\nwas:\n%s", after, before)
	}
	if f.Status != queue.Finished || !strings.Contains(res.Output, ".git") || strings.Contains(res.Output, main) {
		t.Fatalf("the command's git did not use the copy's own repo: %s %q", f.Status, res.Output)
	}
}
