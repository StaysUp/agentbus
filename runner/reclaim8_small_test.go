package runner

// Round 8 of the disk work: the smaller findings on round 7.

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/staysup/agentbus/queue"
)

// The start's sweep of closed copies' leftovers counts in no kind.
func TestRetiredSweepCountsNothing(t *testing.T) {
	r, _ := storageRunner(t)
	if _, ok := r.reclaimDisk(context.Background(), candidate{kind: kindRetired, why: whyStart}); !ok {
		t.Fatal("the sweep did not run")
	}
	r.disk.mu.Lock()
	_, kept := r.disk.freed[kindRetired]
	r.disk.mu.Unlock()
	if kept {
		t.Error("the disk book counts the sweep's leftovers as a kind")
	}
}

// The tight mark's sweep of the blob cache beside a walk: the walk alone
// owns its sizes. Run with -race.
func TestBlobSweepBesideAWalk(t *testing.T) {
	r, root := storageRunner(t)
	blobs := filepath.Join(root, "state", "blobs")
	r.cfg.Storage.BlobCache = blobs
	r.cfg.Storage.SweepBlobCache = func(context.Context) error {
		return os.RemoveAll(filepath.Join(blobs, "old"))
	}
	storageControl(t, r)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 20 {
			besideWrite(filepath.Join(blobs, "old", "b"))
			r.reclaimDisk(context.Background(), candidate{kind: queue.StorageBlobCache, why: whyTight})
		}
	}()
	go func() {
		defer wg.Done()
		for range 20 {
			r.storageStep(context.Background())
		}
	}()
	wg.Wait()
}

// besideWrite writes a file at p while another goroutine may remove its
// folder: an error is the race the test sets up, not a failure.
func besideWrite(p string) {
	if os.MkdirAll(filepath.Dir(p), 0o700) == nil {
		_ = os.WriteFile(p, make([]byte, 4000), 0o600)
	}
}
