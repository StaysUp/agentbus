package runner

// The scratch of a session with no working folder: where its turns run on this
// machine (isolation.MakeScratch). Control names the session whose scratch it is
// (queue.Spec.Scratch); the sessions opened by asking from it share it, and
// their turns share one line (copyKeyOf), so one turn works in it at a time.

import (
	"errors"
	"net/http"
	"os"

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

// dropEmptyScratch removes the scratch this attempt was put in (useScratch) when
// nothing is in it, as its turn is refused at setup: control may then send the
// session to another machine (queue, unpinScratch), and nothing would come back
// for the folder here. An attempt refused its place, a file's or a link's, was put
// in none, and what is there stays.
func (r *Runner) dropEmptyScratch(at *attempt) {
	if at.job.Spec.Scratch != "" && at.folder != "" {
		_ = os.Remove(at.folder) // refuses a folder that holds anything
	}
}

// reclaimScratch removes the scratch recorded removal d names, when no turn made
// after d ran in it. Control names it with the archive of any session that works
// in it, and says Shared while one is open (queue, decideScratch). The caller,
// reclaimRecorded, holds the line its turns run in, so none is running.
func (r *Runner) reclaimScratch(d *recorded) {
	owner := string(d.removal.Scratch)
	dir := isolation.ScratchDir(r.cfg.Scratch, owner)
	if dir == "" || d.removal.Shared {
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
	there, err := isolation.RemoveScratch(r.cfg.Scratch, owner)
	if err != nil {
		d.done.fail(scratchNotGone)
		return
	}
	_ = os.Remove(r.orderPath(copyOrder(d.key))) // the next turns there write their own
	if there {
		d.done.files.Scratch, d.done.files.ScratchBytes = true, n
	}
}
