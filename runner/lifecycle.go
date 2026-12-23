package runner

// The runner's disk lifecycle, always on (0.7.1 item 14, round 5; the
// design's "Disk lifecycle, always on", research/2026-12-21-runner-disk-
// management.md). Whatever the marks say, each storage step (storage.go: at
// start, after each job, once a probe interval) clears what has outlived its
// use:
//
//   - the caches and temps of a copy with no turn for cacheIdle;
//   - a session's run log not written for runLogAge.
//
// This file only picks candidates; each goes, or stays, by reclaimDisk
// (reclaim.go), which reads the facts again under the object's job lock.
// A copy's own files, its record, an agent's home and a session's home are
// never touched: a home can hold a conversation the record cannot rebuild
// (agy keeps its own in .gemini, and a vendor's resume state lives there),
// and a close is reversible, so the runner never removes one on its own. A
// home goes only on an archive or an agent's removal that control recorded
// (removals.go, TestOnlyReclaimRemoves).

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/staysup/agentbus/clock"
	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/workspace"
)

const (
	// cacheIdle is how long a copy goes with no turn before its caches and
	// temps go.
	cacheIdle = 24 * time.Hour
	// runLogAge is how long a session's run log goes unwritten before it
	// goes.
	runLogAge = 30 * 24 * time.Hour
)

// tidy is the always-on lifecycle: it picks the candidates that look due
// at now, and hands each to reclaimDisk.
func (r *Runner) tidy(ctx context.Context, now time.Time) {
	if wd := r.cfg.Workdir; wd != "" {
		parts := r.rebuildable(wd)
		used := r.lastUsed(isolation.Parts(wd), parts)
		for _, p := range parts {
			if ctx.Err() != nil {
				return
			}
			if now.Sub(used[p.Key]) < cacheIdle {
				continue
			}
			kind := queue.StorageCaches
			if p.Kind == isolation.PartTemp {
				kind = queue.StorageTemps
			}
			r.reclaimDisk(ctx, candidate{kind: kind, why: whyIdle, part: p})
		}
	}
	if s := r.cfg.Storage; s.Logs != "" {
		for _, f := range r.oldLogs(s.Logs) {
			if ctx.Err() != nil {
				return
			}
			if f.session != "" && now.Sub(f.at) >= runLogAge {
				r.reclaimDisk(ctx, candidate{kind: queue.StorageLogs, why: whyAge, log: f})
			}
		}
	}
}

// rebuildable is every recorded copy's caches and temps: those in the
// workdir and those under the temp roots outside it (Storage.TempRoots).
func (r *Runner) rebuildable(workdir string) []isolation.Part {
	var out []isolation.Part
	for _, p := range isolation.Parts(workdir) {
		if p.Recorded && !p.Key.IsZero() && (p.Kind == isolation.PartCache || p.Kind == isolation.PartTemp) {
			out = append(out, p)
		}
	}
	return append(out, r.outsideTemps(workdir)...)
}

// outsideTemps is the copies' temps under the temp roots outside the
// runner's folder.
func (r *Runner) outsideTemps(workdir string) []isolation.Part {
	var out []isolation.Part
	if s := r.cfg.Storage; s != nil {
		for _, root := range s.TempRoots {
			out = append(out, isolation.OutsideTemps(root, workdir)...)
		}
	}
	return out
}

// tempRootOf is the temp root outside the runner's folder that holds p, or
// "" when p is in the workdir.
func (r *Runner) tempRootOf(p isolation.Part) string {
	if s := r.cfg.Storage; s != nil {
		dir := filepath.Dir(p.Path)
		for _, root := range s.TempRoots {
			if filepath.Clean(root) == dir {
				return root
			}
		}
	}
	return ""
}

// usedFolder is the folder in the runner's state that records each copy's
// use, by its key (workspace.CopyKey): one file per copy, whose change time
// is when the copy's last job on this runner ended (markUsed), and beside
// it one file per job that runs in the copy, "<key>.job.<job>"
// (markRunning). They outlive a restart; what removes a copy removes its
// record of use, under the copy's lock (endJob, settleInterrupted, clean).
const usedFolder = "copies-used"

// usedPath is the record of copy key's last use, or "" when the runner keeps
// none (no state folder, or a key no file may be named by).
func (r *Runner) usedPath(key workspace.CopyKey) string {
	s := r.cfg.Storage
	if s == nil || s.State == "" || !key.Named() {
		return ""
	}
	return filepath.Join(s.State, usedFolder, key.String())
}

// spaceID is the shape of a job id the runner names a marker by.
var spaceID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// copyKeyOf is the key of job's copy, the one rule (workspace.KeyOf): its
// workspace, or its session for a legacy or hook job with no workspace.
// A removal names them in what it removes: its own workspace is empty on a
// machine the copy is not on, and an agent's home is in no copy.
func copyKeyOf(job queue.Job) workspace.CopyKey {
	if job.Kind == queue.KindFile {
		return workspace.KeyOf(string(job.Spec.FileWorkspace), "")
	}
	if d := job.Spec.Remove; d != nil {
		return workspace.KeyOf(string(d.Workspace), d.Session)
	}
	return workspace.KeyOf(string(job.Spec.Workspace), job.Session)
}

// copyExists says copy key has a record in one of the runner's workdirs.
func (r *Runner) copyExists(key workspace.CopyKey) bool {
	for _, wd := range r.workdirs() {
		if isolation.HasKey(wd, key) {
			return true
		}
	}
	return false
}

// markUsed records at as the last use of copy key. A record that cannot be
// written is logged; the copy's folder times then stand in for it.
func (r *Runner) markUsed(key workspace.CopyKey, at time.Time) bool {
	p := r.usedPath(key)
	if p == "" {
		return false
	}
	err := os.MkdirAll(filepath.Dir(p), 0o700)
	if err == nil {
		err = os.WriteFile(p, nil, 0o600)
	}
	if err == nil {
		err = os.Chtimes(p, at, at)
	}
	if err != nil {
		r.cfg.Logf("runner.disk_used copy=%s failed=%q", key, "the copy's last use could not be recorded")
		return false
	}
	return true
}

// forgetUsed removes copy key's record of last use: its copy is gone.
func (r *Runner) forgetUsed(key workspace.CopyKey) {
	if p := r.usedPath(key); p != "" {
		_ = os.Remove(p)
	}
}

// usedTimes is, by key, each copy's recorded last use.
func (r *Runner) usedTimes() map[workspace.CopyKey]time.Time {
	out := map[workspace.CopyKey]time.Time{}
	s := r.cfg.Storage
	if s == nil || s.State == "" {
		return out
	}
	dir := filepath.Join(s.State, usedFolder)
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		k, ok := workspace.ParseKey(e.Name())
		if !ok || !e.Type().IsRegular() {
			continue
		}
		if fi, err := os.Lstat(filepath.Join(dir, e.Name())); err == nil {
			out[k] = fi.ModTime()
		}
	}
	return out
}

// lastUsed is, by key, when the copy was last used: the one rule both the
// tight mark's order (makeRoom) and the idle rule (tidy) read. It is the end
// of the copy's last job on this runner, from the runner's own record
// (markUsed), which a turn that changes only nested files still moves. Only
// a copy with no such record (one an older runner used, or a record that
// could not be written) falls back to its parts' change times: its copy's
// top folder, its record and space.json, its caches and temps.
func (r *Runner) lastUsed(parts ...[]isolation.Part) map[workspace.CopyKey]time.Time {
	folders := map[workspace.CopyKey]time.Time{}
	for _, ps := range parts {
		for _, p := range ps {
			if p.Key.IsZero() {
				continue
			}
			seen := func(at time.Time) {
				if at.After(folders[p.Key]) {
					folders[p.Key] = at
				}
			}
			if fi, err := os.Lstat(p.Path); err == nil {
				seen(fi.ModTime())
			}
			if p.Kind == isolation.PartRecord {
				if fi, err := os.Lstat(filepath.Join(p.Path, "space.json")); err == nil {
					seen(fi.ModTime())
				}
			}
		}
	}
	used := r.usedTimes()
	out := map[workspace.CopyKey]time.Time{}
	for k, at := range folders {
		out[k] = at
		if u, ok := used[k]; ok {
			out[k] = u
		}
	}
	return out
}

// lastUsedOf is lastUsed of the one copy key, read now.
func (r *Runner) lastUsedOf(key workspace.CopyKey) time.Time {
	var mine []isolation.Part
	for _, p := range append(r.rebuildable(r.cfg.Workdir), isolation.Parts(r.cfg.Workdir)...) {
		if p.Key == key {
			mine = append(mine, p)
		}
	}
	return r.lastUsed(mine)[key]
}

// beginJob marks what job touches as busy for the walk and for reclaimDisk,
// and records that it runs in its copy (markRunning) until endJob: a runner
// that stops first leaves the record, and the next one ages the copy from
// its own start (settleInterrupted).
func (r *Runner) beginJob(job queue.Job, t touch) {
	r.meter.jobBegan(t)
	r.markRunning(job, true)
}

// endJob records the copy's last use as job ends, before the walk its end
// asks for reads it, and lets go of what it touched. Its record of use is
// written or removed only while the job holds its copy's lock (held, its
// place in the line; nil for a job that holds none): a copy that still
// exists is stamped, and a copy the job removed (a close) loses its record.
// So no close that runs once the job lets go can find a stamp the job
// wrote after it (Agy's review of round 8, P1).
func (r *Runner) endJob(job queue.Job, held *copyHolder, t touch) {
	if key := copyKeyOf(job); held != nil && r.holds(key, held) {
		if r.copyExists(key) {
			r.markUsed(key, clock.Now())
		} else {
			r.forgetUsed(key)
		}
	}
	r.markRunning(job, false)
	r.meter.jobEnded(t)
}

// runningSep joins a copy's key and a job's id in the name of the record
// that the job runs in the copy: "<key>.job.<job>". A key holds no dot, so it
// never reads as a copy's record of last use.
const runningSep = ".job."

// markRunning records that job runs in its copy (on), or that it no longer
// does (off).
func (r *Runner) markRunning(job queue.Job, on bool) {
	key := copyKeyOf(job)
	p := r.usedPath(key)
	if p == "" || !spaceID.MatchString(job.ID) {
		return
	}
	p += runningSep + job.ID
	if !on {
		_ = os.Remove(p)
		return
	}
	err := os.MkdirAll(filepath.Dir(p), 0o700)
	if err == nil {
		err = os.WriteFile(p, nil, 0o600)
	}
	if err != nil {
		r.cfg.Logf("runner.disk_used copy=%s failed=%q", key, "the copy's running job could not be recorded")
	}
}

// settleInterrupted reads the records of jobs that ran in a copy when a
// runner here stopped (markRunning). Run calls it once, before any take
// loop starts, so no job of this runner has a record yet. A copy that still
// exists is stamped used now, as the runner starts again, so it ages from
// here, never from the job's start. A copy that is gone loses its record of
// use with its markers. Each marker goes only after its copy's stamp is
// written, or when its copy is gone; each copy is counted once, however
// many markers it had. Every marker of a copy is named by its key, so one
// reading of the copy answers for all of them.
func (r *Runner) settleInterrupted() {
	st := r.cfg.Storage
	if st == nil || st.State == "" {
		return
	}
	dir := filepath.Join(st.State, usedFolder)
	ents, _ := os.ReadDir(dir)
	byKey := map[workspace.CopyKey][]string{}
	var keys []workspace.CopyKey
	for _, e := range ents {
		name, _, ok := strings.Cut(e.Name(), runningSep)
		if !ok || !e.Type().IsRegular() {
			continue
		}
		key, ok := workspace.ParseKey(name)
		if !ok {
			continue
		}
		if byKey[key] == nil {
			keys = append(keys, key)
		}
		byKey[key] = append(byKey[key], e.Name())
	}
	now := clock.Now()
	for _, key := range keys {
		if r.copyExists(key) {
			if !r.markUsed(key, now) {
				continue // the markers stay for the next start
			}
			r.cfg.Logf("runner.disk_used copy=%s interrupted=true jobs=%d", key, len(byKey[key]))
		} else {
			r.forgetUsed(key)
		}
		for _, name := range byKey[key] {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}
