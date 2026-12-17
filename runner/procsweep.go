package runner

// The process sweep from the record (0.6.16). Every turn and command this
// runner starts carries its tag (proctag): its turn id and workspace id in
// its environment. Its end stops what carries its turn (run.stopTagged). What
// a runner that stopped, or stopped answering, never ended is found here: the
// runner reads the tags of its machine's running processes, asks control
// which of their turns ended on it (POST /api/v0/runner/ended; the record is
// the only source of truth), and stops what still runs of those. It does so
// at start, which covers a restart, and every SweepEvery after.

import (
	"context"
	"net/http"
	"time"

	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/proctag"
	"github.com/staysup/agentbus/queue"
)

// SweepEvery is how often the runner sweeps after its first sweep at start.
const SweepEvery = time.Minute

// sweepLoop sweeps at once, then every SweepEvery, until ctx ends.
func (r *Runner) sweepLoop(ctx context.Context) {
	for {
		r.sweepEnded(ctx)
		if !sleep(ctx, SweepEvery) {
			return
		}
	}
}

// sweepEnded stops what still runs of every turn the record says ended on
// this runner, and says how many processes it signalled. A turn this runner
// runs now is never swept, whatever control says: a job taken again after
// control answered is this runner's again. A control that does not know the
// route (older than 0.6.16) sweeps nothing.
func (r *Runner) sweepEnded(ctx context.Context) int {
	ps, err := proctag.List()
	if err != nil {
		return 0
	}
	// A process's own turn, and the turns it runs inside (proctag.Nested): a
	// turn of a scratch up whose outer turn ended here ends with it.
	seen := map[string]bool{}
	var turns []string
	for _, p := range ps {
		if r.runsAny(p) {
			continue
		}
		for _, t := range append([]string{p.Turn}, p.Within...) {
			if t != "" && !seen[t] {
				seen[t] = true
				turns = append(turns, t)
			}
		}
	}
	ended := map[string]bool{}
	for len(turns) > 0 {
		n := min(len(turns), queue.MaxSweepTurns)
		var rep jobs.EndedReply
		status, err := call(ctx, r.short, r.cfg.Queue+"/api/v0/runner/ended", r.token, jobs.EndedAsk{Turns: turns[:n]}, &rep)
		if err != nil || status != http.StatusOK {
			return 0
		}
		for _, t := range rep.Ended {
			ended[t] = true
		}
		turns = turns[n:]
	}
	if len(ended) == 0 {
		return 0
	}
	st := proctag.Stop(func(p proctag.Proc) bool {
		if r.runsAny(p) {
			return false
		}
		for _, t := range append([]string{p.Turn}, p.Within...) {
			if ended[t] {
				return true
			}
		}
		return false
	}, CommandGrace)
	if st.Signalled > 0 {
		r.cfg.Logf("runner.sweep stopped=%d turns=%d left=%d", st.Signalled, len(ended), st.Left)
	}
	return st.Signalled
}

// runsAny says whether this runner runs p's turn, or a turn p runs inside, now.
func (r *Runner) runsAny(p proctag.Proc) bool {
	for _, t := range append([]string{p.Turn}, p.Within...) {
		if t != "" && r.attemptForTurn(t) != nil {
			return true
		}
	}
	return false
}

// sweepWorkspace stops every process that carries workspace's tag, before
// its copy is removed: nothing started in a copy outlives it (a server left
// running in a copy closed later, found 2026-12-10).
func (r *Runner) sweepWorkspace(workspace string) {
	if workspace == "" {
		return
	}
	if st := proctag.Stop(func(p proctag.Proc) bool { return p.Workspace == workspace }, CommandGrace); st.Signalled > 0 {
		r.cfg.Logf("runner.sweep workspace=%s stopped=%d left=%d", workspace, st.Signalled, st.Left)
	}
}
