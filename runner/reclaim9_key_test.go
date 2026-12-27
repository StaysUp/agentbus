package runner

// Round 9 of the disk work: one key for a copy (workspace.CopyKey). Agy's
// cases on round 8, with a copy whose space id (job_...) is not its key
// (ws_...): round 8 locked and listed the copy by its space id, and its jobs
// by its key.

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/testwait"
)

const (
	oddKey   = "ws_0123456789abcdef"
	oddSpace = "job_5a5a5a5a5a5a5a5a"
)

// oddCopy is a runner holding a real copy whose space id is not its key,
// with a cache, and a temp root outside its folder.
func oddCopy(t *testing.T) (r *Runner, copies, outside string) {
	t.Helper()
	r, root := storageRunner(t)
	copies = filepath.Join(root, "work", "copies")
	outside = t.TempDir()
	r.cfg.Storage.TempRoots = []string{outside}
	realCopy(t, copies, oddSpace, oddKey)
	writeN(t, filepath.Join(copies, ".caches", oddSpace, "go-build", "x"), 5000)
	return r, copies, outside
}

// oddTurn is a turn of the copy as queue.Take hands it out.
func oddTurn() queue.Job {
	return queue.Job{ID: "job_7a7a7a7a7a7a7a7a", Kind: queue.KindTurn, Session: "s_0123456789abcdef",
		Spec:      queue.Spec{Workspace: ids.WorkspaceID(oddKey)},
		Workspace: &queue.Workspace{Session: "s_0123456789abcdef", Kind: queue.WorkspaceCopy, Space: oddSpace}}
}

// Agy, case (a): the funnel holds the copy's lock to clear its cache; a turn
// that starts then waits in the same line, behind it.
func TestTurnWaitsForTheClearOfItsCopy(t *testing.T) {
	r, copies, _ := oddCopy(t)
	var cache isolation.Part
	for _, p := range r.rebuildable(copies) {
		if p.Kind == isolation.PartCache {
			cache = p
		}
	}
	if cache.Key != keyOf(t, oddKey) {
		t.Fatalf("the cache is listed under %q, want the copy's key %s", cache.Key, oddKey)
	}
	release, ok := r.tryHoldCopy(cache.Key) // as reclaimPart takes it
	if !ok {
		t.Fatal("the funnel could not hold the copy")
	}
	at := &attempt{r: r, job: oddTurn(), cancel: make(chan struct{}), stale: make(chan struct{})}
	got := make(chan func(), 1)
	go func() {
		rel, _ := r.holdCopy(context.Background(), at)
		got <- rel
	}()
	testwait.Until(t, "the turn waits behind the clear", func() bool {
		r.copiesMu.Lock()
		defer r.copiesMu.Unlock()
		return len(r.copies[keyOf(t, oddKey)]) == 2
	})
	release()
	testwait.Recv(t, "the turn holds its copy once the clear let go", got)()
}

// Agy, case (b): the copy's temps outside the runner's folder, kept under
// its key, are listed, cleared once the copy is idle, and gone after its
// close.
func TestOutsideTempsOfACopyGoByItsKey(t *testing.T) {
	r, copies, outside := oddCopy(t)
	r.cfg.Storage.TestFree = plentyFree
	temps := filepath.Join(outside, oddKey)
	writeN(t, filepath.Join(temps, "s", "a.test"), 4000)
	listed := r.outsideTemps(copies)
	if len(listed) != 1 || listed[0].Key != keyOf(t, oddKey) {
		t.Fatalf("listed %+v, want the copy's temps under its key", listed)
	}
	r.markUsed(keyOf(t, oddKey), time.Now().Add(-25*time.Hour))
	r.tidy(context.Background(), time.Now())
	if _, err := os.Lstat(temps); !os.IsNotExist(err) {
		t.Fatalf("the idle copy's temps outside: %v, want them cleared", err)
	}
	writeN(t, filepath.Join(temps, "s", "b.test"), 4000)
	if f := runClose(t, r, closeJob(oddKey, oddSpace)); f.Status != queue.Finished {
		t.Fatalf("the close ended %+v", f)
	}
	if _, err := os.Lstat(temps); !os.IsNotExist(err) {
		t.Errorf("the closed copy's temps outside: %v, want them gone", err)
	}
}
