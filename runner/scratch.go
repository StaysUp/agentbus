package runner

// The scratch of a session with no working folder: where its turns run on this
// machine (isolation.MakeScratch). Control names the session whose scratch it is
// (queue.Spec.Scratch); the sessions opened by asking from it share it, and
// their turns share one line (copyKeyOf), so one turn works in it at a time.

import (
	"errors"
	"net/http"

	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/queue"
)

const (
	noScratch       = "this runner keeps no scratch folders, so a session with no folder cannot run here"
	scratchNotMade  = "the session's scratch folder could not be made on this machine, so the turn did not start"
	scratchNotGone  = "the session's scratch folder could not be removed whole"
	scratchNotOurs  = "something that is not a folder is where the session's scratch folder goes on this machine, so the turn did not start"
	scratchUsedLate = "the scratch folder stays: a turn asked for after this was decided has used it"
)

// useScratch puts the attempt in its session's scratch, made on first use. One
// that is gone is made again, empty: scratch is not storage.
func (r *Runner) useScratch(at *attempt) *queue.Result {
	if r.cfg.Scratch == "" {
		return &queue.Result{Refused: noScratch, Status: http.StatusServiceUnavailable}
	}
	dir, err := isolation.MakeScratch(r.cfg.Scratch, string(at.job.Spec.Scratch))
	switch {
	case errors.Is(err, isolation.ErrNotScratch):
		return &queue.Result{Refused: scratchNotOurs, Status: http.StatusConflict}
	case err != nil:
		r.cfg.Logf("runner.scratch job=%s failed=%q", at.job.ID, "it could not be made")
		return &queue.Result{Refused: scratchNotMade, Status: http.StatusInternalServerError}
	}
	at.folder = dir
	return nil
}

// reclaimScratch removes the scratch of recorded removal d's session, when no
// turn made after d ran in it. A session opened by asking has none of its own,
// so only the removal of the session whose scratch it is finds one here. The
// caller, reclaimRecorded, holds the line its turns run in, so no turn is.
func (r *Runner) reclaimScratch(d *recorded) {
	dir := isolation.ScratchDir(r.cfg.Scratch, d.removal.Session)
	if dir == "" {
		return
	}
	n, _ := diskBytes(dir, 0)
	switch last, err := r.ranAt(copyOrder(d.key)); {
	case err != nil:
		d.done.fail(copyOrderUnread)
		return
	case last > d.removal.Seq:
		if n > 0 {
			d.done.keep(scratchUsedLate)
		}
		return
	}
	// What its turns left running is stopped first, as for a copy (remove).
	r.sweepWorkspace(d.key.String())
	there, err := isolation.RemoveScratch(r.cfg.Scratch, d.removal.Session)
	if err != nil {
		d.done.fail(scratchNotGone)
		return
	}
	if there {
		d.done.files.Scratch, d.done.files.ScratchBytes = true, n
	}
}
