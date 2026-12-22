package runner

// The runner never removes a session home (disk step 1, his decision of
// 12-22, after Agy's reviews of rounds 9 to 11 each found a conversation
// lost). A home can hold a conversation the record cannot rebuild: agy keeps
// its own in .gemini, and a vendor's resume state lives there. A close is
// reversible, so the home goes only when a person removes it.

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/queue"
)

// An agy home (its conversation in .gemini) and a claude home stay after
// their copies are closed and put away, with free space plenty, after
// clearing under the tight mark, and after the runner starts again.
func TestHomesStayAfterCloseAndPutAway(t *testing.T) {
	for _, kind := range []string{queue.KindClose, queue.KindPutAway} {
		t.Run(kind, func(t *testing.T) {
			const ws = "ws_0123456789abcdef"
			r, _ := closeRig(t, ws, ws)
			storageControl(t, r)
			root := filepath.Dir(r.cfg.Storage.State)
			agy := homeOf(t, root, "s_0123456789abcdef")
			conv := filepath.Join(agy, ".gemini", "conversations", "c1.json")
			writeN(t, conv, 2000)
			claude := homeOf(t, root, "s_fedcba9876543210")
			job := closeJob(ws, ws)
			job.Kind = kind
			if f := runClose(t, r, job); f.Status != queue.Finished {
				t.Fatalf("the %s ended %+v", kind, f)
			}
			r.cfg.Storage.TestFree = plentyFree
			r.tidy(context.Background(), time.Now().Add(400*24*time.Hour))
			r.cfg.Storage.TestFree = func() (int64, error) { return 0, nil }
			r.storageStep(context.Background()) // at the full mark: clears under it too
			again := &Runner{cfg: r.cfg, meter: meter{kick: make(chan struct{}, 1)}}
			again.settleInterrupted()
			again.storageStep(context.Background())
			if _, err := os.Stat(conv); err != nil {
				t.Errorf("agy's conversation after a %s: %v, want it kept", kind, err)
			}
			if _, err := os.Stat(claude); err != nil {
				t.Errorf("a claude home after a %s: %v, want it kept", kind, err)
			}
		})
	}
}

// The retired clean of a copy it holds removes the copy, and leaves its
// session's home; of a copy a job holds, it leaves the copy, its home and
// its record of use, and does not count as done.
func TestRetiredCleanLeavesTheHome(t *testing.T) {
	r, root := storageRunner(t)
	storageControl(t, r)
	copies := filepath.Join(root, "work", "copies")
	const free, held = "s_0123456789abcdef", "s_fedcba9876543210"
	for _, s := range []string{free, held} {
		realCopy(t, copies, s, s)
	}
	freeHome, heldHome := homeOf(t, root, free), homeOf(t, root, held)
	r.clean(context.Background(), queue.Workspace{Session: free, Kind: queue.WorkspaceCopy, Space: free})
	if _, err := os.Stat(filepath.Join(copies, free)); !os.IsNotExist(err) {
		t.Errorf("the free copy after the clean: %v, want it removed", err)
	}
	if _, err := os.Stat(freeHome); err != nil {
		t.Errorf("the cleaned session's home: %v, want it kept", err)
	}
	r.markUsed(keyOf(t, held), time.Now())
	release, _ := r.tryHoldCopy(keyOf(t, held))
	defer release()
	r.clean(context.Background(), queue.Workspace{Session: held, Kind: queue.WorkspaceCopy, Space: held})
	if _, err := os.Stat(filepath.Join(copies, held)); err != nil {
		t.Errorf("the held copy after the clean: %v, want it whole", err)
	}
	if _, err := os.Stat(heldHome); err != nil {
		t.Errorf("the held copy's home after the clean: %v, want it kept", err)
	}
	if _, err := os.Lstat(r.usedPath(keyOf(t, held))); err != nil {
		t.Errorf("the held copy's record of use after the clean: %v, want it kept", err)
	}
	if r.cleaned[held] {
		t.Error("the clean of a held copy counted as done")
	}
}
