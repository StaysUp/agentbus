package runner

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
)

// A job that ran 25 hours and was cut off by the runner stopping leaves its
// copy in use: the runner started again keeps the copy's cache, as it ages
// from the restart, never from the job's start (Codex review of round 6,
// P2).
func TestInterruptedLongJobAgesFromRestart(t *testing.T) {
	r, root := storageRunner(t)
	r.cfg.Storage.TestFree = plentyFree
	copies := filepath.Join(root, "work", "copies")
	ws := "ws_0123456789abcdef"
	copyAt(t, copies, ws, time.Now().Add(-48*time.Hour))
	j := queue.Job{ID: "job_0123456789abcdef", Spec: queue.Spec{Workspace: ids.WorkspaceID(ws)},
		Workspace: &queue.Workspace{Kind: queue.WorkspaceCopy, Space: ws}}
	// The copy's last job ended 25 hours ago, as this one started.
	r.markUsed(keyOf(t, ws), time.Now())
	ageAll(t, time.Now().Add(-25*time.Hour), r.usedPath(keyOf(t, ws)))
	// The job runs 25 hours, and the runner stops before it ends.
	r.beginJob(j, touchOf(j))
	again := &Runner{cfg: r.cfg, meter: meter{kick: make(chan struct{}, 1)}}
	again.settleInterrupted() // as Run does, before its take loops
	again.tidy(context.Background(), time.Now())
	if _, err := os.Stat(filepath.Join(copies, ".caches", ws, "go-build", "x")); err != nil {
		t.Errorf("the cache of a copy whose 25-hour job was cut off: %v, want it kept", err)
	}
}
