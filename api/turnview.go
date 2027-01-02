package api

// A turn as the API answers it. The record (package store) holds what a turn
// did once it started; the queue holds the turn from the moment it is asked
// for. GET /api/v0/turns and /turns/{id} join
// the two, so one turn id answers in every state: submitted, working,
// completed, failed or canceled. AgentBus sets each.

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// Turn is one turn: what the record says of it, and what its job adds.
type Turn struct {
	store.Turn
	// Prompt and Reply are the whole text, served only by GET /api/v0/turns/{id}
	// (the single turn), read from the record at request time. The turn list
	// leaves them empty: it carries facts only.
	Prompt string `json:"prompt,omitempty" doc:"Only on GET /api/v0/turns/{id}: the person's whole words from the turn's turn.started. Absent on the turn list, and absent here when the turn has no prompt text. For a queued turn it is the prompt it was asked with."`
	Output string `json:"output,omitempty" doc:"Only on GET /api/v0/turns/{id}, for a turn with no model (agent shell) once it ended: the end of what its command line wrote to stdout and stderr together, at most 16 KiB, from its run.ended. output_bytes says how much it wrote in all. Absent on the turn list, and for any other turn."`
	Reply  string `json:"reply,omitempty" doc:"Only on GET /api/v0/turns/{id}: the whole text of the reply to the turn's last model call, read from the record. A side call (side on its events, such as a harness's check of a command) is never that call, so its text is never the reply. Absent on the turn list, and absent here while that reply has not come, when it carried no text, or when the turn has no calls."`
	// Replies are every answer the turn gave, oldest first (store.TurnAnswers).
	Replies []store.Answer `json:"replies,omitempty" doc:"Only on GET /api/v0/turns/{id}: every answer the turn gave, oldest first, each with its whole text and the time of its turn.completed. A side call ends nothing, so it gives no answer. A turn can answer more than once, as when Claude Code resumes after its own background command ends; reply is the last answer's text once the turn has ended. Absent on the turn list, and absent here until the turn has answered."`
	// FailedCalls are why the turn's model calls failed (store.FailedCalls).
	FailedCalls []store.FailedCalls `json:"failed_calls,omitempty" doc:"Only on GET /api/v0/turns/{id}: why the turn's model calls failed, one entry for each error and status, with how many calls and the first and last. Side calls count too; a call the agent closed itself, as when its turn is stopped, does not. A turn that completed can have them: its agent tried again. GET /api/v0/turns/{id}/calls has each call. Absent on the turn list, and when no call failed."`
	Kind        string              `json:"kind" doc:"turn. (B15: review is a normal turn, asked with ask_agent, not a kind of its own.)"`
	Asked       *time.Time          `json:"asked,omitempty" doc:"When the turn was asked for. Absent for a turn this service did not run."`
	// Taken is filled by withMachines alone, for the list and the single turn.
	Taken *time.Time `json:"taken,omitempty" doc:"When a runner took the turn: the time of its latest turn.taken, control's own record, the latest when it was taken more than once. From asked to taken the turn waited in control's queue; from taken to started its runner set it up (start_steps says how). Absent until a runner takes it, and for a turn from before 0.7.2, the first to record turn.taken."`
	// StartSteps and CallSteps are read for the single turn alone
	// (store.TurnSteps).
	StartSteps []event.TurnStep `json:"start_steps,omitempty" doc:"Only on GET /api/v0/turns/{id}: what its runner did between taking the turn and recording its run.started, as the steps of that run.started (event steps), the latest start's. Sending the start to control's record and reading the tool list come after, and show as time between started and the first call. For a turn that did not start, the steps its turn.ended carries: what the runner went through before it stopped. Absent on the turn list, and when the record holds none: an older runner, a turn not taken yet, or a start with nothing that took a millisecond."`
	CallSteps  []event.TurnStep `json:"call_steps,omitempty" doc:"Only on GET /api/v0/turns/{id}: what its runner's gateway did with the turn's first call on its own line before sending it on, as the steps of that call's model.requested. When calls before it went nowhere, as when a read of the history failed and the agent tried again, their time and reads are in it too. Between the end of start_steps and that call the runner also sends the start to control's record, reads the tool list and starts the agent, and the agent starts itself: no step has those times. Absent on the turn list, and when the record holds none: an older runner, no call yet, or a call prepared in under a millisecond with nothing read."`
	Ahead      int              `json:"ahead,omitempty" doc:"For a queued turn: how many jobs are ahead of it in its workspace's lane, as POST /api/v0/turns describes. Absent when nothing in the lane is ahead."`
	// NotBefore is the job's, while it is queued and no runner has taken it.
	NotBefore *time.Time `json:"not_before,omitempty" doc:"For a queued turn with a start time, such as one that continues a turn whose vendor could not be reached: the turn starts no earlier than this. Past it and still queued, it waits as any turn does. Absent when it has no start time, and once a runner took it or it ended."`
	// Machine is filled by withMachines alone, for the list and the single turn.
	Machine string `json:"machine,omitempty" names:"machine,leave" doc:"The machine the turn ran on (con_ and 16 hex digits), as id in GET /api/v0/runners names it: the runner on its turn.taken, the latest one if there are several. For a turn that still waits, the machine that will run it, when only one may: the one its folder or its session's earlier work is on. A machine removed since is still named. Absent otherwise means not known: any machine may still take the turn, it ended before a runner started on it, or the record does not say, as for a turn from before 0.7.2, the first to record turn.taken."`
	// WaitReason and WaitWhy are filled by withMachines alone, for a turn
	// that waits for its agent's needs, or for a machine whose runner is
	// finishing or does not run.
	WaitReason string `json:"wait_reason,omitempty" doc:"For a queued turn: why it waits, besides jobs ahead of it, when that is known. runner_finishing: the runner of the machine it will run on (machine) was asked to stop and finishes its running turns first, taking no new ones, as at an upgrade (finishing in GET /api/v0/runners): the runner is being replaced, and the turn starts on the next one once those turns have ended. needs_unmet: no connected machine it may run on has all that its agent needs (from.needs and needs on the agent), or none has said yet; it starts on the first that has. Needs never end a turn. machine_offline: only one machine may run it (machine), and that one is not connected, for a turn of an agent and a command alike: it joined and its runner has not run yet, or it ran and went away; the turn starts once its runner runs. A removed machine is none of these. More reasons may come: read one you do not know by wait_why. Absent when nothing is known of it, as for a turn that waits for a free runner."`
	WaitWhy    string `json:"wait_why,omitempty" doc:"wait_reason in words for the person, such as: The runner of build-box is being replaced: new turns start when its running turns end (1 still running). For needs_unmet it says what is missing and how to get it, in at most 300 bytes, and names a machine and what is on it only to a key that may list machines (listRunners). For machine_offline it says what to run on the machine, as not_running in GET /api/v0/runners does, and with no name or address to a key that may not list machines. What an agent made from a package file needs, or one with needs of its own, is told only to a key that may read the agent (getAgent or listAgents). A step of an automation, whose answer the record keeps, is told neither. Absent with wait_reason."`
}

// TurnList is a page of turns.
type TurnList struct {
	Store string `json:"store" doc:"The store id. Send it back as store."`
	Seq   int64  `json:"seq" doc:"The seq the list was computed at. Send it back as after to stream from here."`
	Turns []Turn `json:"turns" doc:"The first page: the queued turns, then the turns that started, newest first. Later pages: started turns only. A turn that ended before it started is among the started turns, by when it was asked for, on one page only; it does not count toward limit."`
	// NextBefore is the before for the next, older page.
	NextBefore *int64 `json:"next_before" doc:"The before for the next, older page, or null when there are no older turns. A page stops at limit turns or at 4 MiB of rows, whichever comes first."`
}

// OneTurn is the answer to GET /api/v0/turns/<id>.
type OneTurn struct {
	Store string `json:"store" doc:"The store id. Send it back as store."`
	Seq   int64  `json:"seq" doc:"The seq the turn was computed at. Send it back as after to stream from here."`
	Turn  Turn   `json:"turn"`
}

const (
	defaultTurnLimit = 100
	maxTurnLimit     = 1000
)

// turnSession is the session a job's turn runs in. B15: with the review kind
// gone, every turn job runs in its own session.
func turnSession(j queue.Job) string {
	return j.Session
}

// view is t with what its job adds. j is nil for a turn no job of this
// service ran.
func (a *API) view(t store.Turn, j *queue.Job) Turn {
	v := Turn{Turn: t, Kind: queue.KindTurn}
	if j == nil {
		return v
	}
	v.Kind = j.Kind
	asked := j.Created
	v.Asked = &asked
	// One rule: a turn runs until its job has ended, unless it was stopped.
	// The record says a turn ended when its agent exits; its job ends a
	// moment later, once its runner has reported its changes. Until then the
	// turn reads running, so a client that waits for an end can apply or
	// review at once. A stopped turn reads stopped once its tree has ended,
	// as the stop says; but one with a time limit that no person stopped
	// may have been stopped by its limit, so it reads running until its job
	// says how it ended, and never canceled on its way to failed (#487).
	limitStop := j.Spec.TimeLimit > 0 && !j.CancelRequested
	if j.Ended == nil && v.State != queue.TurnSubmitted && (v.State != queue.TurnCanceled || limitStop) {
		v.State, v.Ended = queue.TurnWorking, nil
	}
	// Once its job has ended, how the turn ended is the job's: control
	// decides it once, as the job ends (runner/lease.go), and the record's
	// run.ended says only how the agent ended. A turn whose agent finished
	// but whose changes control never got ended failed, and reads so.
	if j.Ended != nil && j.Kind == queue.KindTurn {
		if s := queue.TurnState(j.State); s != v.State && (s == queue.TurnCompleted || s == queue.TurnFailed || s == queue.TurnCanceled) {
			v.State = s
			if v.Ended == nil {
				v.Ended = j.Ended
			}
			if s == queue.TurnFailed && v.Error == "" {
				res, _ := queue.ReadResult(j.Result)
				v.Error = firstNonEmpty(firstNonEmpty(res.Error, res.Refused), j.Reason)
			}
		}
		// A turn its time limit ended says so, in fixed wording, whatever
		// its agent said as it was stopped.
		if j.State == queue.Failed && j.Reason == queue.ReasonTimeout {
			v.State, v.Error = queue.TurnFailed, queue.TimedOutWhy(j.Spec.TimeLimit)
		}
	}
	return v
}

// waiting is the turn of a job whose turn has not started: queued, or ended
// before it started, with why.
func (a *API) waiting(j queue.Job) Turn {
	sp := j.Spec
	// No started: it has not started. asked says when it was asked for.
	t := store.Turn{ID: j.Turn, Session: turnSession(j), Harness: sp.Harness, AgentID: sp.AgentID, Model: sp.Model,
		State: queue.TurnState(j.State), Message: j.Links.Message}
	// Who asked for it, as its turn.started will say once it starts. The
	// job id stays out: it is the queue's, not the API's.
	switch l := j.Links; {
	case l.Retry != nil:
		t.Origin = &event.Origin{Kind: event.OriginRetry, Session: turnSession(j), Turn: l.Retry.Of}
	case l.ResultOf != nil:
		t.Origin = &event.Origin{Kind: event.OriginResult, Session: l.ResultOf.Session, Turn: l.ResultOf.Turn,
			TurnKind: l.ResultOf.Kind, Agent: l.ResultOf.Agent, ReplyTo: l.ResultOf.ReplyTo,
			Automation: l.ResultOf.Automation, Run: l.ResultOf.Run}
	case l.Fired != nil:
		t.Origin = &event.Origin{Kind: event.OriginOn, On: l.Fired.On, Due: &l.Fired.Due}
	case l.Step != nil:
		t.Origin = event.StepOrigin(l.Step.Automation, l.Step.Run, l.Step.Step, l.AskedIn(), l.AskedBy())
	case l.Chain != nil && l.Chain.By != "":
		t.Origin = &event.Origin{Kind: event.OriginAsked, Session: l.Chain.BySession, Turn: l.Chain.By}
	}
	if j.Ended != nil {
		t.Ended = j.Ended
		res, _ := queue.ReadResult(j.Result)
		t.Error = firstNonEmpty(res.Refused, res.Error)
		if t.State == queue.TurnCanceled {
			t.Stopped = true
		}
	}
	v := a.view(t, &j)
	if j.State == queue.Queued && j.Kind == queue.KindTurn {
		v.Ahead, _ = a.turnsAhead(j.ID)
		if !j.Taken {
			v.NotBefore = j.NotBefore
		}
	}
	return v
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// started says the job's turn has started: its record holds it.
func started(j queue.Job) bool { return startedTurn(j) != "" }

// GET /api/v0/turns: a page of turns, newest first.
func (a *API) turns(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	tq := store.TurnQuery{Limit: defaultTurnLimit}
	tq.Session = q.Get("session")
	if q.Has("before") {
		n, err := strconv.ParseInt(q.Get("before"), 10, 64)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "before must be a whole number, 1 or more")
			return
		}
		tq.Before = n
	}
	if q.Has("limit") {
		n, err := strconv.Atoi(q.Get("limit"))
		if err != nil || n < 1 || n > maxTurnLimit {
			writeError(w, http.StatusBadRequest, "limit must be from 1 to 1000")
			return
		}
		tq.Limit = n
	}
	// Each turn is asked of the caller's policy in its session, before the page is cut,
	// so a page is full of what the caller may read. The door asked the session query's,
	// when sent.
	c := callerOf(r)
	may := func(session string) bool { return c.keepsIn("listTurns", session) }
	if tq.Session == "" && !(policy.SeesAll(c.Chain) && policy.Everything(c.Chain)) {
		reads, kept := 0, make(map[string]bool)
		tq.Keep = func(sessions []string) (map[string]bool, error) {
			// A first read tells most callers all they need. One of few turns goes on, over
			// others', and who made every session is kept with the session list.
			var err error
			if reads++; reads == 2 {
				_, err = a.cfg.Store.Sessions(-1, 0, 1, func(all []store.Session) ([]store.Session, error) { return nil, c.knowRows(all) })
			}
			if err == nil {
				err = c.know(sessions)
			}
			if err != nil {
				return nil, err
			}
			for _, s := range sessions {
				if _, asked := kept[s]; !asked {
					kept[s] = may(s)
				}
			}
			return kept, c.failed()
		}
	}
	list, err := a.cfg.Store.Turns(tq)
	if err != nil {
		a.internal(w)
		return
	}
	out := TurnList{Store: list.Store, Seq: list.Seq, Turns: []Turn{}, NextBefore: list.NextBefore}
	var queued []queue.Job
	if a.cfg.Queue != nil && tq.Before == 0 {
		waiting, err := a.cfg.Queue.Waiting(queue.DefaultTeam)
		if err != nil {
			a.internal(w)
			return
		}
		for _, j := range waiting {
			if started(j) || (tq.Session != "" && turnSession(j) != tq.Session) {
				continue
			}
			// A running job waits here until its turn starts. Its turn.created
			// and its record reach control apart, so the record decides, as
			// in findTurn: a turn it holds is listed from it, once. A turn
			// that started after the page was read (list.Seq) is not on the
			// page, so it stays here.
			if j.State == queue.Running {
				rec, err := a.cfg.Store.Turns(store.TurnQuery{Turn: j.Turn, Limit: 1})
				if err != nil {
					a.internal(w)
					return
				}
				if len(rec.Turns) > 0 && rec.Turns[0].StartedSeq <= list.Seq {
					continue
				}
			}
			queued = append(queued, j)
		}
	}
	jobs := map[string]queue.Job{}
	if a.cfg.Queue != nil && len(list.Turns) > 0 {
		ids := make([]string, len(list.Turns))
		for i, t := range list.Turns {
			ids[i] = t.ID
		}
		if jobs, err = a.cfg.Queue.JobsByTurns(queue.DefaultTeam, ids); err != nil {
			a.internal(w)
			return
		}
	}
	never, err := a.neverStarted(tq, list)
	if err != nil {
		a.internal(w)
		return
	}
	// A job that ended between the two queue reads is in both: it is listed
	// once, as ended.
	ended := map[string]bool{}
	for _, j := range never {
		ended[j.ID] = true
	}
	for _, j := range queued {
		if !ended[j.ID] {
			out.Turns = append(out.Turns, a.waiting(j))
		}
	}
	for _, t := range list.Turns {
		// A turn that ended before it started goes where it was asked for,
		// among the turns that started.
		for len(never) > 0 && never[0].Created.After(t.Started) {
			out.Turns = append(out.Turns, a.waiting(never[0]))
			never = never[1:]
		}
		var jp *queue.Job
		if j, ok := jobs[t.ID]; ok && turnSession(j) == t.Session {
			jp = &j
		}
		out.Turns = append(out.Turns, a.view(t, jp))
	}
	for _, j := range never {
		out.Turns = append(out.Turns, a.waiting(j))
	}
	// Those that did not start are the queue's, and asked here.
	in := make([]string, len(out.Turns))
	for i, t := range out.Turns {
		in[i] = t.Session
	}
	if err := c.know(in); err != nil {
		a.internal(w)
		return
	}
	kept := out.Turns[:0]
	for _, t := range out.Turns {
		if may(t.Session) {
			kept = append(kept, t)
		}
	}
	out.Turns = kept
	if err := errors.Join(a.withMachines(c, out.Turns), a.withOrigins(c, originsOf(out.Turns))); err != nil {
		a.internal(w)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// withMachines fills each turn's machine: from the record once a runner started
// on it, else, while it waits, from the queue when only one machine may take it.
// Each is one read for the page. It says why a turn waits, as c may read it.
func (a *API) withMachines(c *caller, turns []Turn) error {
	refs := make([]store.TurnRef, len(turns))
	for i, t := range turns {
		refs[i] = store.TurnRef{Session: t.Session, Turn: t.ID}
	}
	taken, err := a.cfg.Store.TurnsTaken(refs)
	if err != nil {
		return err
	}
	see := a.seenBy(c)
	var waits []string
	for i := range turns {
		t := &turns[i]
		t.Error = see.removedTold(t.Error, t.ErrorOf, t.ID)
		if !taken[i].Time.IsZero() {
			at := taken[i].Time
			t.Taken = &at
		}
		// Only a machine's id is answered, never a sign-in's (run_...).
		if queue.ConnectorShape.MatchString(taken[i].Machine) {
			t.Machine = taken[i].Machine
		} else if t.StartedSeq == 0 && t.Ended == nil {
			waits = append(waits, t.ID)
		}
	}
	if len(waits) == 0 {
		return nil
	}
	fixed, err := a.cfg.Queue.FixedMachines(queue.DefaultTeam, waits)
	if err != nil {
		return err
	}
	placed, err := a.cfg.Queue.Placements(queue.DefaultTeam, waits)
	if err != nil {
		return err
	}
	view, err := a.machinesFor(c, "listRunners")
	if err != nil {
		return err
	}
	bound := false // some waiting turn waits for one machine
	for i := range turns {
		if t := &turns[i]; t.Machine == "" && t.StartedSeq == 0 && t.Ended == nil {
			t.Machine = fixed[t.ID]
			bound = bound || t.Machine != ""
			if p, ok := placed[t.ID]; ok {
				if why := p.For(view.has, view.names).WaitWhy(listsMachines(c), !p.Private || a.seesAgent(c, p.Agent)); why != "" {
					t.WaitReason, t.WaitWhy = waitNeedsUnmet, why
				}
			}
		}
	}
	if !bound {
		return nil
	}
	// A turn that waits for a machine whose runner is finishing says so
	// (queue.Runner.FinishingNow): the runner reports it, this only reads it. So does
	// one whose machine is not connected (queue.Runner.OfflineWhy). Not one whose
	// needs the machine lacks: the next runner there cannot start it. A removed
	// machine has no row here.
	rows, err := a.cfg.Queue.MachineRows(queue.DefaultTeam)
	if err != nil {
		return err
	}
	now := a.cfg.Now()
	waiting := make(map[string]bool, len(waits))
	for _, id := range waits {
		waiting[id] = true
	}
	type wait struct{ reason, why string }
	why := map[string]wait{}
	for _, rn := range rows {
		named, name := view.names(rn.MachineID()), rn.Name
		if !named {
			name = "its machine"
		}
		if f := rn.FinishingNow(now); f != nil {
			why[rn.MachineID()] = wait{waitRunnerFinishing, runnerFinishingWhy(name, f.Turns)}
		} else if off := rn.OfflineWhy(now, named); off != "" {
			why[rn.MachineID()] = wait{waitMachineOffline, off}
		}
	}
	for i := range turns {
		t := &turns[i]
		if w, ok := why[t.Machine]; ok && waiting[t.ID] && t.WaitReason == "" {
			t.WaitReason, t.WaitWhy = w.reason, w.why
		}
	}
	return nil
}

// waitNeedsUnmet is a turn's wait_reason while no connected machine it may run on
// has what its agent's package needs (queue.Placement.WaitWhy).
const waitNeedsUnmet = "needs_unmet"

// waitMachineOffline is a turn's wait_reason while the one machine that may run it is
// not connected.
const waitMachineOffline = "machine_offline"

// waitRunnerFinishing is a turn's wait_reason while the runner of its
// machine finishes its running turns before it stops.
const waitRunnerFinishing = "runner_finishing"

// runnerFinishingWhy is the wait_why of a turn that waits for the machine
// name, whose runner is finishing with turns still running.
func runnerFinishingWhy(name string, turns int) string {
	why := "The runner of " + name + " is being replaced: new turns start when its running turns end"
	if turns > 0 {
		return why + " (" + strconv.Itoa(turns) + " still running)."
	}
	return why + "."
}

// neverStarted is the jobs whose turn ended before it started, such as a
// turn stopped while queued, that belong on this page of started turns. A
// page holds those asked for before the earliest start of every newer page's
// turns (to), and, when older pages follow, at or after the earliest start of
// this page's turns and every newer one (from). Pages go down by seq, and a
// later turn can have an earlier clock, so both bounds are minimums over all
// turns from the page's oldest up: each only moves back in time from page to
// page, and each such turn is on exactly one page. The record holds no such
// turn; the queue does.
func (a *API) neverStarted(tq store.TurnQuery, list store.TurnList) ([]queue.Job, error) {
	if a.cfg.Queue == nil {
		return nil, nil
	}
	var from, to time.Time
	if tq.Before > 0 {
		t, ok, err := a.cfg.Store.FirstStartSince(tq.Session, tq.Before)
		if err != nil {
			return nil, err
		}
		if ok {
			to = t
		}
	}
	if list.NextBefore != nil {
		t, ok, err := a.cfg.Store.FirstStartSince(tq.Session, list.Turns[len(list.Turns)-1].StartedSeq)
		if err != nil {
			return nil, err
		}
		if ok {
			from = t
		}
	}
	return a.cfg.Queue.NeverStarted(queue.DefaultTeam, tq.Session, from, to)
}

// GET /api/v0/turns/<id>: one turn, in any state. session picks one
// session's turn: the same turn id can be in two. Without it the newest is
// answered. wait holds the read until the turn ends (turnwait.go).
func (a *API) getTurn(w http.ResponseWriter, r *http.Request, id string) {
	if !a.waitForTurn(w, r, id) {
		return
	}
	t, found, err := a.oneTurn(w, r, id)
	if err != nil || !found {
		return
	}
	one := []Turn{t}
	if err := errors.Join(a.withMachines(callerOf(r), one), a.withOrigins(callerOf(r), originsOf(one))); err != nil {
		a.internal(w)
		return
	}
	list := a.cfg.Store
	writeJSON(w, http.StatusOK, OneTurn{list.ID(), list.Last(), one[0]})
}

// oneTurn reads turn id, as its session query picks it. It has answered when
// err is set or found is false.
func (a *API) oneTurn(w http.ResponseWriter, r *http.Request, id string) (Turn, bool, error) {
	rec, j, ok := a.findTurn(w, r, id)
	if !ok {
		return Turn{}, false, nil
	}
	if rec == nil {
		v := a.waiting(*j)
		// A queued turn has no record yet: its whole prompt is the one it was
		// asked with, from the job's spec.
		v.Prompt = j.Spec.Prompt
		// One that ended before it started may say what its runner went
		// through (its turn.ended).
		var err error
		if v.StartSteps, v.CallSteps, err = a.cfg.Store.TurnSteps(v.Session, v.ID); err != nil {
			a.internal(w)
			return Turn{}, false, err
		}
		return v, true, nil
	}
	v := a.view(*rec, j)
	// The single turn carries the whole prompt and reply, read from the
	// record now; the list carries neither.
	prompt, reply, found, err := a.cfg.Store.TurnText(v.Session, v.ID)
	if err != nil {
		a.internal(w)
		return Turn{}, false, err
	}
	if found {
		v.Prompt, v.Reply = prompt, reply
	}
	if v.Output, err = a.cfg.Store.TurnOutput(v.Session, v.ID); err != nil {
		a.internal(w)
		return Turn{}, false, err
	}
	if v.Replies, err = a.cfg.Store.TurnAnswers(v.Session, v.ID); err != nil {
		a.internal(w)
		return Turn{}, false, err
	}
	if v.FailedCalls, err = a.cfg.Store.FailedCalls(v.Session, v.ID); err != nil {
		a.internal(w)
		return Turn{}, false, err
	}
	if v.StartSteps, v.CallSteps, err = a.cfg.Store.TurnSteps(v.Session, v.ID); err != nil {
		a.internal(w)
		return Turn{}, false, err
	}
	// A call the agent closed, as when its turn was stopped, did not fail.
	v.FailedCalls = slices.DeleteFunc(v.FailedCalls, func(f store.FailedCalls) bool {
		return f.Status == 0 && f.Error == gateway.AgentClosed
	})
	return v, true, nil
}

// findTurn finds turn id, as its session query picks it: rec is the record's
// turn, nil for a turn that has not started (queued, or ended before it
// started), and j the job this service runs it by, nil when it has none. One
// of the two is set when ok is true. GET /api/v0/turns/{id} and every route
// under it find a turn here, so a turn one of them answers the others know.
// It has answered when ok is false.
func (a *API) findTurn(w http.ResponseWriter, r *http.Request, id string) (rec *store.Turn, j *queue.Job, ok bool) {
	tq := store.TurnQuery{Turn: id, Limit: 1}
	if q := r.URL.Query(); q.Has("session") {
		tq.Session = q.Get("session")
		if !sessionID.MatchString(tq.Session) {
			writeError(w, http.StatusBadRequest, "session must match "+sessionID.String())
			return nil, nil, false
		}
	}
	// The job first, then the record: a turn that starts between the two
	// reads is then in the record, never taken for one that did not start.
	if a.cfg.Queue != nil {
		got, err := a.cfg.Queue.JobByTurn(queue.DefaultTeam, id)
		switch {
		case err == nil:
			if tq.Session == "" || turnSession(got) == tq.Session {
				j = &got
			}
		case !errors.Is(err, queue.ErrNotFound):
			a.internal(w)
			return nil, nil, false
		}
	}
	list, err := a.cfg.Store.Turns(tq)
	if err != nil {
		a.internal(w)
		return nil, nil, false
	}
	if len(list.Turns) > 0 {
		if j != nil && turnSession(*j) != list.Turns[0].Session {
			j = nil
		}
		return &list.Turns[0], j, true
	}
	// A message offered as a note is no turn until it runs (queue.Job.Hidden).
	if j != nil && !j.Hidden() {
		return nil, j, true
	}
	writeError(w, http.StatusNotFound, noTurn)
	return nil, nil, false
}

// sessionOfTurn is the session of turn id that a request picks: the session
// query when sent, else the turn's newest. "" when there is no such turn.
func (a *API) sessionOfTurn(id, session string) (string, error) {
	if session != "" {
		return session, nil
	}
	list, err := a.cfg.Store.Turns(store.TurnQuery{Turn: id, Limit: 1})
	if err != nil {
		return "", err
	}
	if len(list.Turns) > 0 {
		return list.Turns[0].Session, nil
	}
	if a.cfg.Queue == nil {
		return "", nil
	}
	j, err := a.cfg.Queue.JobByTurn(queue.DefaultTeam, id)
	if errors.Is(err, queue.ErrNotFound) {
		return "", nil
	}
	return turnSession(j), err
}

// callOfTurn serves a route on one model call of turn {id}: {call} must be one
// of the turn's calls.
func callOfTurn(h func(*API, http.ResponseWriter, *http.Request, string)) func(*API, http.ResponseWriter, *http.Request, string) {
	return func(a *API, w http.ResponseWriter, r *http.Request, turn string) {
		call := r.PathValue("call")
		// The call must be of the turn in the session the request names, or
		// the turn's newest: the session a turn token's check read.
		session, err := a.sessionOfTurn(turn, r.URL.Query().Get("session"))
		if err != nil {
			a.internal(w)
			return
		}
		in, err := a.cfg.Store.InTurn(call, session, turn)
		if err != nil {
			a.internal(w)
			return
		}
		if !in {
			writeError(w, http.StatusNotFound, "this turn has no such call; GET /api/v0/turns/{id}/calls lists them")
			return
		}
		h(a, w, r, call)
	}
}

// OneSession is the answer to GET /api/v0/sessions/<id>. Its detail is
// inside the session, as a turn's detail is inside the turn.
type OneSession struct {
	Store   string  `json:"store" doc:"The store id. Send it back as store."`
	Seq     int64   `json:"seq" doc:"The seq the session was computed at."`
	Session Session `json:"session"`
}

// GET /api/v0/sessions/<id>
func (a *API) getSession(w http.ResponseWriter, r *http.Request, id string) {
	// The one door: resolve the session to its workspace and answer 404 for an id
	// the record knows no session by, so a workspace id cannot masquerade as a
	// session and be shown with its copy.
	ws, ok := a.requireSession(w, id)
	if !ok {
		return
	}
	snap, err := a.cfg.Store.Snapshot()
	if err != nil {
		a.internal(w)
		return
	}
	out := OneSession{Store: snap.Store, Seq: snap.Seq}
	// A known session the snapshot lists carries its archived view; one known
	// only through its turns (no session.created row) is shown by its id and its
	// resolved workspace, so its closed state still reads.
	rec := store.Session{ID: id, Workspace: string(ws)}
	for _, s := range snap.Sessions {
		if s.ID == id {
			rec = s
			break
		}
	}
	closed := map[ids.WorkspaceID]time.Time{}
	// A session with no folder has no copy: its runner is said on it below.
	if a.cfg.Queue != nil && rec.Scratch == "" {
		// The copy is the workspace's, so a session with no turn of its own still
		// shows its workspace's copy.
		wsp, ok, err := a.cfg.Queue.Workspace(queue.DefaultTeam, ws)
		if err != nil {
			a.internal(w)
			return
		}
		if ok && wsp.Closed != nil {
			closed[ws] = *wsp.Closed
		}
	}
	// Archived comes from rec (the store snapshot's session.archived); closed
	// is annotated from the queue.
	out.Session = a.withClosed(rec, closed)
	states, err := a.sessionStates([]store.Session{rec})
	if err != nil {
		a.internal(w)
		return
	}
	runners, err := a.scratchRunners([]store.Session{rec})
	if err != nil {
		a.internal(w)
		return
	}
	out.Session.State, out.Session.Runner = states[id], runners[rec.Scratch]
	if err := a.sessionWhys(callerOf(r), []*Session{&out.Session}); err != nil {
		a.internal(w)
		return
	}
	if err := a.withAgentNames(callerOf(r), []*Session{&out.Session}); err != nil {
		a.internal(w)
		return
	}
	if err := a.withMine(callerOf(r), []*Session{&out.Session}); err != nil {
		a.internal(w)
		return
	}
	if err := a.withOrigins(callerOf(r), originsOfSessions([]*Session{&out.Session})); err != nil {
		a.internal(w)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
