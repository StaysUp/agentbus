package runner

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
)

// A copy picked as idle is kept when a job used it after it was picked: the
// age is read again under the copy's lock (Codex review of round 5, P2).
func TestIdleCandidateReadsLastUseAgain(t *testing.T) {
	r, root := storageRunner(t)
	r.cfg.Storage.TestFree = plentyFree
	copies := filepath.Join(root, "work", "copies")
	ws := "ws_0123456789abcdef"
	copyAt(t, copies, ws, time.Now().Add(-25*time.Hour))
	var picked []isolation.Part
	for _, p := range r.rebuildable(copies) {
		if p.Key == keyOf(t, ws) && p.Kind == isolation.PartCache {
			picked = append(picked, p)
		}
	}
	if len(picked) != 1 {
		t.Fatalf("picked %+v, want the copy's cache", picked)
	}
	// A job of the copy runs and ends after the pick.
	j := queue.Job{Spec: queue.Spec{Workspace: ids.WorkspaceID(ws)}}
	runHeld(t, r, j)
	if _, ok := r.reclaimDisk(context.Background(), candidate{kind: queue.StorageCaches, why: whyIdle, part: picked[0]}); ok {
		t.Fatal("the cache of a copy used after it was picked was removed")
	}
	if _, err := os.Stat(filepath.Join(copies, ".caches", ws, "go-build", "x")); err != nil {
		t.Errorf("the cache: %v, want it kept", err)
	}
}

// A run log picked as 30 days old is kept when it was written after it was
// picked: its age is read again under the lock (Codex review of round 5, P2).
func TestAgedLogCandidateReadsItsAgeAgain(t *testing.T) {
	r, root := storageRunner(t)
	r.cfg.Storage.TestFree = plentyFree
	p := filepath.Join(root, "state", "logs", "runs", "s_old.log")
	writeN(t, p, 4000)
	ageAll(t, time.Now().Add(-31*24*time.Hour), p)
	logs := r.oldLogs(filepath.Join(root, "state", "logs"))
	if len(logs) != 1 {
		t.Fatalf("logs %+v, want the run log", logs)
	}
	now := time.Now()
	if err := os.Chtimes(p, now, now); err != nil { // its session's turn writes it
		t.Fatal(err)
	}
	if _, ok := r.reclaimDisk(context.Background(), candidate{kind: queue.StorageLogs, why: whyAge, log: logs[0]}); ok {
		t.Fatal("a run log written after it was picked was removed")
	}
	if _, err := os.Stat(p); err != nil {
		t.Errorf("the run log: %v, want it kept", err)
	}
}

// A job that started and never ended (the runner stopped) leaves a fresh
// stamp of its copy's use: a runner started again keeps the copy's cache,
// whose last stamp before was two days old (Codex review of round 5, P2).
func TestCrashedJobLeavesAFreshStamp(t *testing.T) {
	r, root := storageRunner(t)
	r.cfg.Storage.TestFree = plentyFree
	copies := filepath.Join(root, "work", "copies")
	ws := "ws_0123456789abcdef"
	copyAt(t, copies, ws, time.Now().Add(-48*time.Hour))
	j := queue.Job{ID: "job_0123456789abcdef", Spec: queue.Spec{Workspace: ids.WorkspaceID(ws)}}
	r.markUsed(keyOf(t, ws), time.Now())
	ageAll(t, time.Now().Add(-48*time.Hour), r.usedPath(keyOf(t, ws)))
	r.beginJob(j, touchOf(j)) // and the runner stops here
	again := &Runner{cfg: r.cfg, meter: meter{kick: make(chan struct{}, 1)}}
	again.settleInterrupted() // as Run does, before its take loops
	again.tidy(context.Background(), time.Now())
	if _, err := os.Stat(filepath.Join(copies, ".caches", ws, "go-build", "x")); err != nil {
		t.Errorf("the cache of a copy whose job was running when the runner stopped: %v, want it kept", err)
	}
}

// storageControl is a control that keeps the storage of the last report it
// was sent, and answers last with it.
func storageControl(t *testing.T, r *Runner) (last func() *queue.StorageReport) {
	t.Helper()
	var mu sync.Mutex
	var held *queue.StorageReport
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case strings.HasSuffix(req.URL.Path, "/heartbeat"):
			var b jobs.RunnerBeat
			if json.NewDecoder(req.Body).Decode(&b) == nil && b.Capabilities != nil && b.Capabilities.Storage != nil {
				mu.Lock()
				held = b.Capabilities.Storage
				mu.Unlock()
			}
			json.NewEncoder(w).Encode(jobs.RunnerBeatReply{Protocol: jobs.ProtocolVersion})
		default:
			w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	r.cfg.HTTP, r.cfg.Queue = srv.Client(), srv.URL
	r.ctlProto.Store(jobs.ProtocolVersion)
	return func() *queue.StorageReport {
		mu.Lock()
		defer mu.Unlock()
		return held
	}
}

// Under the full mark, control holds a report that says full and taking no
// turns before the always-on lifecycle runs, not only after (Codex review of
// round 5, P2): what control holds as the lifecycle clears its first item.
func TestDiskStateReportedBeforeTidy(t *testing.T) {
	r, root := storageRunner(t)
	copyAt(t, filepath.Join(root, "work", "copies"), "ws_0123456789abcdef", time.Now().Add(-48*time.Hour))
	last := storageControl(t, r)
	var seen *queue.StorageReport
	asked := false
	logf := r.cfg.Logf
	r.cfg.Logf = func(f string, a ...any) {
		if !asked && strings.HasPrefix(f, "runner.disk_cleared") {
			seen, asked = last(), true
		}
		logf(f, a...)
	}
	r.storageStep(context.Background())
	if !asked {
		t.Fatal("the lifecycle cleared nothing")
	}
	if seen == nil || seen.State != queue.DiskFull || seen.TakesTurns() {
		t.Fatalf("control's storage while the lifecycle ran: %+v, want full and taking no turns", seen)
	}
}

// The funnel clearing a copy's temps outside the runner's folder, beside a
// storage step, shares the disk book without a race (Codex review of round
// 5, P2; since round 8 a close removes its own temps in its backend, and the
// funnel's own clearing is the second writer). Run with -race.
func TestCloseTempsBesideStorageStep(t *testing.T) {
	r, root := storageRunner(t)
	copies := filepath.Join(root, "work", "copies")
	outside := t.TempDir()
	r.cfg.Storage.TempRoots = []string{outside}
	ws := "ws_0123456789abcdef"
	copyAt(t, copies, ws, time.Now())
	storageControl(t, r)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 20 {
			besideWrite(filepath.Join(outside, ws, "s", "a.test"))
			// The disk is full: the tight mark clears the copy's temps
			// outside the runner's folder, through the funnel.
			for _, p := range r.outsideTemps(copies) {
				r.reclaimDisk(context.Background(), candidate{kind: queue.StorageTemps, why: whyTight, part: p})
			}
		}
	}()
	go func() {
		defer wg.Done()
		for range 20 {
			r.storageStep(context.Background())
		}
	}()
	wg.Wait()
	if r.disk.freedOf(queue.StorageTemps) <= 0 {
		t.Errorf("freed %d temps, want the funnel's counted", r.disk.freedOf(queue.StorageTemps))
	}
}
