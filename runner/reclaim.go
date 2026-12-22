package runner

// Every removal the runner makes on its own goes through reclaimDisk (0.7.2 item
// 14, round 6; replacing the mechanism after Codex's review of round 5 found
// four removals made on the strength of a fact read earlier, the shape of
// round 2's log finding). Callers pass only a candidate: what might go, and
// the rule it might go by. It is only for what the runner removes on its
// own: a job removes its own object itself, through the backend, as part of
// its work (a close removes its copy, with its temps outside the workdir,
// in isolation.Close). reclaimDisk takes the object's job lock without
// waiting, skipping the candidate when the lock is held, then reads again,
// under that lock, every fact the rule rests on, and only then removes:
//
//   - a copy's cache or temps (in the workdir or under a temp root outside
//     it): the copy's job lock (tryHoldCopy), no job of the copy running, a
//     record for the copy, and the rule: the disk still under its target
//     (tight), or the copy's last use 24 h back (idle, lastUsedOf);
//   - a log: the meter's lock (the lock a job's start takes, jobBegan), no
//     job of its session running, and the rule: a rotated log with the disk
//     under its target (tight), or a session's run log unwritten 30 days,
//     read again (age). A session's run log never goes to make room: it is
//     not rebuildable;
//   - the turns' temp folders in the runner's own root (turn_temps): the
//     engine reads again, under its pin's lock, which turns a process still
//     runs for, and removes only the folders of none (run.Engine.
//     ClearIdleTemps), after a sweep or under the tight mark;
//   - the blob cache past its grace (blob_cache, tight): the disk still
//     under its target; the sweep's own grace keeps a blob a job fetched;
//   - what closed copies left (retired, at start): no job running on this
//     runner; the sweep reads again that each has no record.
//
// No caller passes a lock or a decision in: the funnel takes every lock
// itself, so no running job can skip its busy check (round 8, replacing
// round 7's held lock, which a busy count could block or a job could pass).
//
// Each removal and each refusal is logged (runner.disk_cleared,
// runner.disk_kept, runner.disk_clear ... failed) and counted in the disk
// book. TestOnlyReclaimRemoves holds the rule: no other runner code removes a
// copy's part or a log on its own, and no runner code removes a session
// home at all (a home can hold a conversation the record cannot rebuild; it
// goes only when a person removes it).

import (
	"context"
	"os"
	"path/filepath"

	"github.com/staysup/agentbus/clock"
	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
)

// The rules a candidate may go by, as the log names them.
const (
	whyTight = "tight"
	whyIdle  = "idle"
	whyAge   = "age"
	whyStart = "start"
	whySwept = "swept" // after the sweep of ended turns' processes
)

// kindTurnTemps is the turns' temp folders in the runner's own root
// (run.Engine.ClearIdleTemps). What it frees counts as temps.
const kindTurnTemps = "turn_temps"

// kindRetired is what closed copies left out of every copy's way, swept at
// start (isolation.SweepRemoved). It is no storage kind of the report.
const kindRetired = "retired"

// candidate is something the runner might remove, and the rule it might go
// by. It carries no decision: reclaimDisk reads the facts again.
type candidate struct {
	// kind is the storage kind: caches, temps, logs or blob_cache, or
	// kindRetired.
	kind string
	// why is the rule: whyTight, whyIdle, whyAge or whyStart.
	why string
	// part is a copy's cache or temps (caches, temps).
	part isolation.Part
	// log is a log file (logs).
	log oldLog
	// measure is how turn_temps counts what it frees: on the tight disk
	// only; nil counts nothing.
	measure run.Measure
}

// reclaimDisk removes c when, under its object's job lock, the facts its rule
// rests on still hold, and answers the bytes removed and whether it removed
// it.
func (r *Runner) reclaimDisk(ctx context.Context, c candidate) (int64, bool) {
	var n int64
	var ok bool
	switch c.kind {
	case queue.StorageCaches, queue.StorageTemps:
		n, ok = r.reclaimPart(c)
	case queue.StorageLogs:
		n, ok = r.reclaimLog(c)
	case queue.StorageBlobCache:
		n, ok = r.reclaimBlobs(ctx, c)
	case kindTurnTemps:
		n, ok = r.reclaimTurnTemps(c)
	case kindRetired:
		ok = r.reclaimRetired(c)
	}
	// What closed copies left is no kind of the report: nothing to count.
	switch {
	case ok && c.kind == kindTurnTemps:
		r.disk.add(queue.StorageTemps, n)
	case ok && c.kind != kindRetired:
		r.disk.add(c.kind, n)
	}
	return n, ok
}

// kept logs that c stays, and why.
func (r *Runner) diskKept(c candidate, name, why string) {
	r.cfg.Logf("runner.disk_kept kind=%s %s why=%s kept=%q", c.kind, name, c.why, why)
}

// reclaimPart is reclaimDisk of a copy's cache or temps.
func (r *Runner) reclaimPart(c candidate) (int64, bool) {
	p, wd := c.part, r.cfg.Workdir
	name := "copy=" + p.Key.String()
	if wd == "" || p.Key.IsZero() {
		return 0, false
	}
	root := r.tempRootOf(p)
	// The copy's own key, the one its jobs lock by (workspace.CopyKey).
	release, held := r.tryHoldCopy(p.Key)
	if !held {
		r.diskKept(c, name, "a job of the copy runs or waits")
		return 0, false
	}
	defer release()
	m := &r.meter
	m.mu.Lock()
	busy := m.copies[p.Key] > 0
	m.mu.Unlock()
	switch {
	case busy:
		r.diskKept(c, name, "a job of the copy runs")
		return 0, false
	case c.why == whyTight && !r.underTarget():
		r.diskKept(c, name, "the disk is back above its target")
		return 0, false
	case c.why == whyIdle && clock.Now().Sub(r.lastUsedOf(p.Key)) < cacheIdle:
		r.diskKept(c, name, "the copy was used within the day")
		return 0, false
	case c.why != whyTight && c.why != whyIdle:
		return 0, false
	}
	var dev uint64
	if s := r.cfg.Storage; s != nil {
		if fi, err := os.Lstat(s.Work); err == nil {
			dev = devOf(fi)
		}
	}
	var n int64
	var err error
	if root != "" {
		n, _ = diskBytes(p.Path, devFor(p.Path, "", 0))
		err = isolation.ClearOutsideTemp(root, wd, p.Key)
	} else {
		n, _ = diskBytes(p.Path, dev)
		err = isolation.ClearRebuildable(wd, p)
	}
	if err != nil {
		r.cfg.Logf("runner.disk_clear kind=%s %s why=%s failed=%q", c.kind, name, c.why, "it could not be removed")
		return 0, false
	}
	m.mu.Lock()
	m.made()
	m.dirtyCopies[p.Key] = true
	m.mu.Unlock()
	r.cfg.Logf("runner.disk_cleared kind=%s %s bytes=%d why=%s", c.kind, name, n, c.why)
	return n, true
}

// reclaimLog is reclaimDisk of a log file.
func (r *Runner) reclaimLog(c candidate) (int64, bool) {
	f := c.log
	name := "name=" + filepath.Base(f.path)
	m := &r.meter
	if !m.mu.TryLock() {
		r.diskKept(c, name, "a job is starting or ending")
		return 0, false
	}
	defer m.mu.Unlock()
	if f.session != "" && m.busy[f.session] > 0 {
		r.diskKept(c, name, "a job of its session runs")
		return 0, false
	}
	fi, err := os.Lstat(f.path)
	if os.IsNotExist(err) {
		return 0, false
	}
	if err != nil || !fi.Mode().IsRegular() {
		r.diskKept(c, name, "it is not a log file")
		return 0, false
	}
	switch {
	case c.why == whyAge && (f.session == "" || clock.Now().Sub(fi.ModTime()) < runLogAge):
		r.diskKept(c, name, "it was written within 30 days")
		return 0, false
	case c.why == whyTight && f.session != "":
		r.diskKept(c, name, "a session's run log goes by its age only")
		return 0, false
	case c.why == whyTight && !r.underTarget():
		r.diskKept(c, name, "the disk is back above its target")
		return 0, false
	case c.why != whyAge && c.why != whyTight:
		return 0, false
	}
	n := blocksOf(fi)
	if err := os.Remove(f.path); err != nil && !os.IsNotExist(err) {
		r.cfg.Logf("runner.disk_clear kind=%s %s why=%s failed=%q", c.kind, name, c.why, "a log could not be removed")
		return 0, false
	}
	m.markDirty(stateName)
	r.cfg.Logf("runner.disk_cleared kind=%s %s bytes=%d why=%s", c.kind, name, n, c.why)
	return n, true
}

// underTarget says the disk, read now, is under the tight mark plus roomShare
// of the disk: clearing under the tight mark goes on.
func (r *Runner) underTarget() bool {
	d := r.readDisk()
	return d.read && d.free < d.tightMark+d.total*roomShare/100
}

// markDirty marks name for the next walk to measure again, as a job's end
// does. The caller holds m.mu.
func (m *meter) markDirty(name string) {
	m.made()
	m.dirty[name] = true
}

// reclaimBlobs is reclaimDisk of the blob cache past its grace, under the
// tight mark.
func (r *Runner) reclaimBlobs(ctx context.Context, c candidate) (int64, bool) {
	s := r.cfg.Storage
	if c.why != whyTight || s == nil || s.SweepBlobCache == nil {
		return 0, false
	}
	if !r.underTarget() {
		r.diskKept(c, "", "the disk is back above its target")
		return 0, false
	}
	before, _ := diskBytes(s.BlobCache, 0)
	if err := s.SweepBlobCache(ctx); err != nil {
		r.cfg.Logf("runner.disk_clear kind=%s why=%s failed=%q", c.kind, c.why, "the blob cache could not be swept")
		return 0, false
	}
	after, _ := diskBytes(s.BlobCache, 0)
	// The walk measures it again; only the walk loop touches its sizes.
	m := &r.meter
	m.mu.Lock()
	m.markDirty(stateName)
	m.mu.Unlock()
	n := before - after
	if n <= 0 {
		return 0, false
	}
	r.cfg.Logf("runner.disk_cleared kind=%s bytes=%d why=%s", c.kind, n, c.why)
	return n, true
}

// reclaimRetired is reclaimDisk of what closed copies left, at start, in
// each of the runner's workdirs.
func (r *Runner) reclaimRetired(c candidate) bool {
	if c.why != whyStart {
		return false
	}
	if r.busy.Load() > 0 {
		r.diskKept(c, "", "a job runs")
		return false
	}
	ok := true
	for _, wd := range r.workdirs() {
		if err := isolation.SweepRemoved(wd); err != nil {
			r.cfg.Logf("isolation.sweep_failed workdir=%q", wd)
			ok = false
		}
	}
	return ok
}

// reclaimTurnTemps is reclaimDisk of the turns' temp folders in the
// runner's own root. The engine holds the lock a turn takes as it books its
// folder, and reads again, under it, which turns a process still runs for.
func (r *Runner) reclaimTurnTemps(c candidate) (int64, bool) {
	if r.cfg.Engine == nil {
		return 0, false
	}
	return r.cfg.Engine.ClearIdleTemps(c.measure), true
}
