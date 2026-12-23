package runner

// Round 8 of the disk work: a close removes its copy's temps outside the
// runner's folder in the backend's close, as its own work. Agy's cases on
// round 7, where the funnel refused them.

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/queue"
)

// closeJob is a close as queue.Take hands it out: its spec names the
// workspace (the copy's key), and Workspace the copy's space.
func closeJob(key, space string) queue.Job {
	return queue.Job{ID: "job_c0c0c0c0c0c0c0c0", Kind: queue.KindClose, Session: "s_0123456789abcdef",
		Spec:      queue.Spec{Workspace: ids.WorkspaceID(key)},
		Workspace: &queue.Workspace{Session: "s_0123456789abcdef", Kind: queue.WorkspaceCopy, Space: space}}
}

// realCopy opens a real copy of a small folder under copies as space id,
// keyed by key.
func realCopy(t *testing.T, copies, id, key string) {
	t.Helper()
	src := t.TempDir()
	writeN(t, filepath.Join(src, "a.txt"), 100)
	b, _ := isolation.Get(isolation.Copy)
	s, err := b.Open(isolation.Request{ID: id, Key: keyOf(t, key), Workdir: copies, Folder: src})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = isolation.Close(s) })
}

// runClose runs job as runAttempt does: its busy marks, its copy's line, its
// work, its end.
func runClose(t *testing.T, r *Runner, job queue.Job) queue.Finish {
	t.Helper()
	at := &attempt{r: r, job: job, cancel: make(chan struct{}), stale: make(chan struct{})}
	touched := touchOf(job)
	r.beginJob(job, touched)
	release, ok := r.holdCopy(context.Background(), at)
	if !ok {
		t.Fatal("the close could not hold its copy")
	}
	f := r.closeWork(at)
	r.endJob(job, at.copyHeld, touched)
	release()
	return f
}

// closeRig is a runner with a temp root outside its folder, and a real copy
// space under key, whose temps there hold a file.
func closeRig(t *testing.T, key, space string) (r *Runner, temps string) {
	t.Helper()
	r, root := storageRunner(t)
	copies := filepath.Join(root, "work", "copies")
	outside := t.TempDir()
	r.cfg.Storage.TempRoots = []string{outside}
	realCopy(t, copies, space, key)
	temps = filepath.Join(outside, key)
	writeN(t, filepath.Join(temps, "s", "a.test"), 4000)
	r.markUsed(keyOf(t, key), time.Now())
	return r, temps
}

func wantClosed(t *testing.T, r *Runner, f queue.Finish, temps, key string) {
	t.Helper()
	if f.Status != queue.Finished {
		t.Fatalf("the close ended %+v, want finished", f)
	}
	if _, err := os.Lstat(temps); !os.IsNotExist(err) {
		t.Errorf("the copy's temps outside the runner's folder: %v, want them removed with the copy", err)
	}
	if _, err := os.Lstat(r.usedPath(keyOf(t, key))); !os.IsNotExist(err) {
		t.Errorf("the closed copy's record of use: %v, want none", err)
	}
}

// Agy, case 1: the close's spec and its Workspace name the same copy, so its
// busy count on it is 2. The close still removes the copy's temps.
func TestCloseRemovesTempsWhenItsNamesRepeat(t *testing.T) {
	const ws = "ws_0123456789abcdef"
	r, temps := closeRig(t, ws, ws)
	wantClosed(t, r, runClose(t, r, closeJob(ws, ws)), temps, ws)
}

// Agy, case 2: a turn waits behind the close in the copy's line, with its
// busy mark set. The close still removes the copy's temps.
func TestCloseRemovesTempsWithAWaiterBehind(t *testing.T) {
	const ws = "ws_0123456789abcdef"
	r, temps := closeRig(t, ws, ws)
	waiter := queue.Job{ID: "job_7a7a7a7a7a7a7a7a", Kind: queue.KindTurn, Session: "s_0123456789abcdef",
		Spec: queue.Spec{Workspace: ids.WorkspaceID(ws)}, Workspace: &queue.Workspace{Space: ws}}
	r.meter.jobBegan(touchOf(waiter))
	defer r.meter.jobEnded(touchOf(waiter))
	wantClosed(t, r, runClose(t, r, closeJob(ws, ws)), temps, ws)
}

// Agy, case 3: the copy's space id is not its key (the workspace id that
// keys its lock and its temps). The close still removes the temps.
func TestCloseRemovesTempsWhenSpaceIsNotKey(t *testing.T) {
	const ws, space = "ws_0123456789abcdef", "job_5a5a5a5a5a5a5a5a"
	r, temps := closeRig(t, ws, space)
	wantClosed(t, r, runClose(t, r, closeJob(ws, space)), temps, ws)
}
