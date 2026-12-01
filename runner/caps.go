package runner

// What this runner reports of itself (queue.Capabilities): its machine, its
// isolation backends, its harnesses as its own probe finds them, and its
// machine's id with the folders it holds. Reported at enroll, and on a heartbeat
// once its first probe ends and every harness.ProbeEvery after.

import (
	"context"
	"net/http"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/wall"
)

// caps is what the runner can report now. harnesses is nil before a probe,
// and walled before a wall probe.
func (r *Runner) caps(harnesses []harness.Report, walled *wall.Result) *queue.Capabilities {
	// What each harness's own models cache held after the latest turn.
	if seen := r.cfg.Engine.Models(); len(seen) > 0 {
		harnesses = slices.Clone(harnesses)
		for i, h := range harnesses {
			if m, ok := seen[h.Name]; ok {
				at := m.At
				harnesses[i].Models, harnesses[i].ModelsAt = m.Names, &at
			}
		}
	}
	c := &queue.Capabilities{OS: runtime.GOOS, Arch: runtime.GOARCH, Isolation: isolation.Available(), Harnesses: harnesses}
	if walled != nil {
		c.Wall = &queue.WallReport{Engine: wall.Engine, Version: walled.Version, Levels: walled.Levels, Problem: walled.Problem, NoSockets: walled.NoSockets}
	}
	if f := r.cfg.Folders; f != nil {
		// This machine, and the folders the runner holds on it.
		// compat 0.6: drop connector. The caps go to control, whose decode is
		// strict (jobs.decode DisallowUnknownFields), so a build before 0.6
		// refuses an unknown field. Send the id under the old key alone; a 0.6
		// control reads it through MachineID (machine or connector). The key
		// retires here when 0.5 runners are no longer served.
		c.Connector = f.Machine()
		for _, fo := range f.List(queue.MaxFolders) {
			c.Folders = append(c.Folders, queue.FolderInfo{Ref: fo.Ref, Name: fo.Name})
		}
	}
	return c
}

// report probes the harnesses and sends what the runner can do, now and
// every harness.ProbeEvery, until ctx ends. Without LookPath it finds no
// harness; Take still hands it a job on a harness no runner has, whose
// engine then refuses it with how to install the program.
//
// The wall is probed beside the harnesses, on a loop of its own, and each
// result is sent as it ends. A Copy turn waits for the first wall probe (no
// runner takes it before one is reported), so neither probe waits for the
// other: run one after the other, a Copy turn after a runner started waited
// for every harness's status command too (found 2026-11-30: two
// cross-process tests timed out under -race).
func (r *Runner) report(ctx context.Context, wg *sync.WaitGroup) {
	defer wg.Done()
	if r.cfg.Wall != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.every(ctx, func() {
				w := r.cfg.Wall(ctx)
				if ctx.Err() != nil {
					return
				}
				r.probeMu.Lock()
				r.walled = &w
				r.probeMu.Unlock()
				r.beat(ctx)
			})
		}()
	}
	r.every(ctx, func() {
		hs := harness.ProbeAll(ctx, r.cfg.LookPath, r.cfg.Environ)
		if ctx.Err() != nil {
			return
		}
		r.probeMu.Lock()
		r.probed = hs
		r.probeMu.Unlock()
		r.beat(ctx)
	})
}

// every runs probe now and every harness.ProbeEvery, until ctx ends.
func (r *Runner) every(ctx context.Context, probe func()) {
	for {
		probe()
		select {
		case <-ctx.Done():
			return
		case <-time.After(harness.ProbeEvery):
		}
	}
}

// beat sends the runner's capabilities now, with its last probe's harnesses:
// after each probe, and from a folder job that registered a folder, so GET
// /api/v0/folders lists it before the job ends, without waiting for a probe.
// One report at a time, each read while it is sent: the folders only grow,
// so whichever report control handles last holds every folder.
func (r *Runner) beat(ctx context.Context) {
	r.beatMu.Lock()
	defer r.beatMu.Unlock()
	r.probeMu.Lock()
	hs, walled := r.probed, r.walled
	r.probeMu.Unlock()
	status, err := call(ctx, r.short, r.cfg.Queue+"/api/v0/runner/heartbeat", r.token,
		jobs.RunnerBeat{Capacity: r.cfg.Capacity, Labels: r.cfg.Labels, Capabilities: r.caps(hs, walled)}, nil)
	if err != nil || status != http.StatusOK {
		r.cfg.Logf("runner.report_failed status=%d", status)
	}
}

// wallReading is one reading of this runner's last wall probe, for one turn
// that must run in a wall of the level: refusal says why the runner cannot
// run it, or "" when the probe lists the level, and noSockets is then the
// shape the turn's wall is built in (wall.Result.NoSockets). The same
// reading allows the turn and names the shape, and goes with the turn to
// what builds its wall (run.Request.WallNoSockets): a second reading, taken
// when the wall was built, could come from a later probe that failed and
// name the open shape on a machine where only the closed one holds (found
// in review 2026-11-29, t_f7f7177fbdaec80a).
func (r *Runner) wallReading(level string) (refusal string, noSockets bool) {
	r.probeMu.Lock()
	w := r.walled
	r.probeMu.Unlock()
	switch {
	case w == nil:
		return "this turn must run in a " + level + " wall, and this runner has not probed for one yet; it probes when it starts", false
	case w.Problem != "":
		return "this turn must run in a " + level + " wall, and this runner cannot build one: " + w.Problem, false
	case !slices.Contains(w.Levels, level):
		return "this turn must run in a " + level + " wall, and this runner's build cannot put one around a turn: upgrade agentbus on this machine", false
	}
	return "", w.NoSockets
}

// folderPath is the path of the folder a job names: by reference, from this
// runner's folders; or, for a job stored before references, its path,
// which the runner registers. ok is false when the reference is not one of
// this machine's.
func (r *Runner) folderPath(path, ref, machine string) (string, bool) {
	switch {
	case ref != "":
		if r.cfg.Folders == nil || machine != r.cfg.Folders.Machine() {
			return "", false
		}
		return r.cfg.Folders.Path(ref)
	case path != "" && r.cfg.Folders != nil:
		if _, err := r.cfg.Folders.Register(path); err != nil {
			return "", false
		}
	}
	return path, true
}

// folderUnknown refuses a job whose folder reference this runner does not hold.
const folderUnknown = "this runner does not hold the folder the job names; a session runs on its folder's machine, and GET /api/v0/folders lists each folder with its machine"
