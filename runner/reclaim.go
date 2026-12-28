package runner

// Every removal the runner makes on its own goes through reclaimDisk (0.7.1 item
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
//   - a session's home, its scratch, its workspace's copy and an agent's home (recorded):
//     only what control recorded as archived or removed (a remove job,
//     removals.go). It waits for the copy's line to empty, or for the
//     agent's last turn here, and then reads whether a turn made after the
//     decision ran there: if one did, it stays;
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
// copy's part or a log on its own, and one path alone removes a home
// (reclaimRecorded), on a decision in control's record. The runner never works
// out by itself that a home may go: it can hold a conversation the record
// cannot rebuild.

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/staysup/agentbus/clock"
	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/workspace"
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

// kindRecorded is what an archive or an agent's removal in control's record
// takes from this machine (removals.go). Only a remove job makes such a
// candidate. The storage report shows it by its next walk.
const kindRecorded = "recorded"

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
	// recorded is the decision (kindRecorded).
	recorded *recorded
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
	case kindRecorded:
		// The disk book is the storage loop's own, and a job runs beside it.
		return r.reclaimRecorded(ctx, c)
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

// Why what a decision takes stays: a turn made after it ran there.
const (
	copyUsedSince = "the copy stays: a turn asked for after this was decided has used it"
	homeUsedSince = "the home stays: a turn asked for after this was decided has used it"
)

// Why a recorded removal failed. Fixed wording: an error of the system's can
// name a path.
const (
	copyOrderUnread = "this runner could not read which turns used the workspace's copy, so the copy was not removed"
	homeOrderUnread = "this runner could not read which turns used the session's home, so the home was not removed"
	copyNotGone     = "the workspace's copy could not be removed"
	homeNotGone     = "the home could not be removed whole"
	copyUnreadAt    = "the workspace's copy is on the machine but its record cannot be read, so the copy was not removed; the runner's log names where the record is"
)

// reclaimRecorded is reclaimDisk of what a decision in control's record takes:
// the one path that removes a home. What it did is in c.recorded.done.
func (r *Runner) reclaimRecorded(ctx context.Context, c candidate) (int64, bool) {
	d := c.recorded
	if d == nil || d.removal.Event == "" || d.removal.Seq <= 0 || r.cfg.Engine == nil {
		return 0, false
	}
	rm, done := d.removal, d.done
	name := "event=" + rm.Event
	if rm.Agent != "" {
		// A removed agent never comes back, so there is no order to read.
		if !r.agentUse.remove(ctx, d.stale, rm.Agent) {
			done.left = true
			return 0, false
		}
		defer r.agentUse.leave(rm.Agent)
		// Nor may the probe of homes run a tool there meanwhile, which would
		// write the folder again.
		r.homesMu.Lock()
		defer r.homesMu.Unlock()
		if dir, there := r.cfg.Engine.AgentHome(rm.Agent); there {
			done.files.HomeBytes, _ = diskBytes(dir, 0)
			done.files.Home = true
		}
		if err := r.cfg.Engine.RemoveAgentHome(rm.Agent); err != nil {
			done.files.Home, done.files.HomeBytes = false, 0
			done.fail(homeNotGone)
		}
		done.files.HomeGone = done.failed == ""
	} else {
		release, ok := r.waitForCopy(ctx, d.key, d.stale)
		if !ok {
			done.left = true
			return 0, false
		}
		defer release()
		r.reclaimCopy(d, d.key)
		r.reclaimScratch(d)
		r.reclaimHome(d)
	}
	n := done.files.HomeBytes + done.files.CopyBytes + done.files.ScratchBytes
	switch {
	case done.failed != "":
		r.cfg.Logf("runner.disk_clear kind=%s %s why=%s failed=%q", c.kind, name, c.why, done.failed)
	case done.files.Kept != "":
		r.diskKept(c, name, done.files.Kept)
	}
	if done.files.Home || done.files.Copy || done.files.Scratch {
		r.cfg.Logf("runner.disk_cleared kind=%s %s session=%s agent=%s home=%v copy=%v scratch=%v bytes=%d why=%s", c.kind, name,
			rm.Session, rm.Agent, done.files.Home, done.files.Copy, done.files.Scratch, n, c.why)
	}
	return n, done.failed == ""
}

// reclaimCopy removes the copy key of recorded removal d, when d takes it and
// no turn made after d ran in it. The caller, reclaimRecorded, holds its line.
func (r *Runner) reclaimCopy(d *recorded, key workspace.CopyKey) {
	if !d.removal.Copy {
		return
	}
	switch last, err := r.ranAt(copyOrder(key)); {
	case err != nil:
		d.done.fail(copyOrderUnread)
		return
	case last > d.removal.Seq:
		d.done.keep(copyUsedSince)
		return
	}
	var bytes int64
	there := false
	work, dev := r.workDisk()
	for _, wd := range r.workdirs() {
		for _, p := range append(isolation.Parts(wd), r.outsideTemps(wd)...) {
			if p.Key == key {
				n, _ := diskBytes(p.Path, devFor(p.Path, work, dev))
				bytes, there = bytes+n, true
			}
		}
	}
	if err := r.remove(d.copy, key); err != nil {
		why := copyNotGone
		if errors.Is(err, isolation.ErrSpaceUnread) {
			why = copyUnreadAt
		}
		d.done.fail(why)
		return
	}
	r.forgetUsed(key)
	_ = os.Remove(r.orderPath(copyOrder(key))) // the next copy's turns write their own
	d.done.files.Copy, d.done.copyGone = there, true
	if there {
		d.done.files.CopyBytes = bytes
	}
}

// reclaimHome removes the session's home of recorded removal d, when no turn of
// the session made after d ran. The caller, reclaimRecorded, holds the line of
// the copy its turns run in.
func (r *Runner) reclaimHome(d *recorded) {
	switch last, err := r.ranAt(homeOrder(d.removal.Session)); {
	case err != nil:
		d.done.fail(homeOrderUnread)
		return
	case last > d.removal.Seq:
		d.done.keep(homeUsedSince)
		return
	}
	dir, there := r.cfg.Engine.SessionHome(d.removal.Session)
	if !there {
		d.done.files.HomeGone = true
		return
	}
	n, _ := diskBytes(dir, 0)
	if err := r.cfg.Engine.RemoveHome(d.removal.Session); err != nil {
		d.done.fail(homeNotGone)
		return
	}
	_ = os.Remove(r.orderPath(homeOrder(d.removal.Session)))
	d.done.files.Home, d.done.files.HomeGone, d.done.files.HomeBytes = true, true, n
}
