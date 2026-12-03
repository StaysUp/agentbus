package jobs

// A runner's record of a turn, sent to the control plane while the turn
// runs and once more at its end, so the control plane's record holds the
// turn as a turn on its own machine does: what a cockpit reads (GET
// /api/v0/sessions, /turns, /calls), while the turn runs. Each event keeps
// its id, so a batch sent twice is stored once. No runner path reaches
// the control plane: an event's folder (the copy's, on the runner) is
// dropped; its folder_ref stays. A turn's start and its run's name the folder
// control's own record holds for the job's workspace instead: the person's
// folder on agentbus up, whose built-in runner is a process of its own, and
// none on a server, which knows another machine's folder by reference only.

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/staysup/agentbus/applied"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// RecordBatch is the body of POST /api/v0/runner/attempts/{id}/record: events of
// the attempt's turn, as the runner's own record stored them.
type RecordBatch struct {
	Number int               `json:"number" doc:"The attempt's number."`
	Events []json.RawMessage `json:"events" doc:"The turn's events, at most 500, each with its id and the job's turn id as turn."`
}

// RunnerKinds are the event kinds a runner may send in a RecordBatch: those
// its run engine (run/), its gateway and adapters, and its replay write for
// a turn. Every other kind is control's own and is refused: events.dropped
// (the store's, marking other sessions'), turn.changed and turn.applied
// (control's record of a job's end, outcome.go), plan.usage (control's
// reading of a subscription it holds, gateway/plan.go; taken from a runner
// only for a turn on its tool's own login, own.go), tools.listed
// (control's tool server), session.renamed (the API), control's operations
// in no session, the retired kinds, and a program's x.* kinds.
var RunnerKinds = map[event.Kind]bool{
	event.TurnStarted: true, event.ModelRequested: true, event.ModelResponded: true,
	event.ToolRequested: true, event.ToolCompleted: true, event.TurnCompleted: true,
	event.RunStarted: true, event.RunEnded: true, event.ContextAdded: true,
	event.NetworkRefused: true, event.SchemaUnexpected: true, event.ReplayFailed: true,
	event.HistoryShortened: true, event.HistoryCompacted: true,
	event.ToolRefused: true, event.CallRefused: true, event.VendorCalled: true,
	// A runner's gateway raises approval.requested when it holds an Ask, and
	// records approval.decided itself when the hold times out or the agent
	// disconnects (gateway/hold.go); both must reach control's record, so the
	// approval lists and then stops listing. A person's answer is control's own
	// approval.decided (api/approvals.go), written directly.
	event.ApprovalRequested: true, event.ApprovalDecided: true,
}

// RecordAck answers a RecordBatch: how many events were new.
type RecordAck struct {
	Stored int `json:"stored"`
}

// Recorder is the control plane's record, for a runner's turn.
type Recorder interface {
	AppendOnce(e event.Event) (bool, error)
	CallSession(exchange string) (session string, found bool, err error)
	OtherTurns(exchange, session, turn string) (bool, error)
	Continuation(session string) (store.Continuation, error)
	TurnText(session, turn string) (prompt, reply string, found bool, err error)
	// ApprovalEvents are every approval.requested and approval.decided, oldest
	// first: the decision read (decision.go) derives a held approval's state
	// from them.
	ApprovalEvents() ([]event.Event, error)
	// Applied is a workspace's applied state, folded from the record, its one
	// owner: the queue reads it for apply, preview, discard and update.
	Applied(ws ids.WorkspaceID) (applied.State, error)
	// CostOfTurns is what the turns named have cost, for the queue's cost
	// cap (queue.CostReader).
	CostOfTurns(turns []string) (float64, error)
	// Workspace is a workspace as control's record holds it: its folder, for
	// a runner's turn.started and run.started (record).
	Workspace(id ids.WorkspaceID) (store.Workspace, bool, error)
	// WorkspaceUsedAfter says whether the workspace was used after a record
	// seq, for a put-away (queue.ActivityReader).
	WorkspaceUsedAfter(ws ids.WorkspaceID, after int64) (bool, error)
	// OpenHoldsOfTurn are the runs of a turn the record saw start and not end
	// (closeOpenRuns).
	OpenHoldsOfTurn(turn string) ([]store.OpenHold, error)
	// Made says AgentBus made the session (queue.MadeReader): control puts
	// it on every turn job in an existing session.
	Made(session string) (bool, error)
	// TurnClosed says the turn's run has a run.ended: its child has exited, so
	// its token and stand-in no longer work (tokens.go), even while the runner
	// is still finishing the attempt.
	TurnClosed(session, turn string) (bool, error)
	Finder
}

func (s *Server) record(w http.ResponseWriter, r *http.Request, rn queue.Runner) {
	if s.cfg.Record == nil {
		fail(w, http.StatusNotFound, "this service keeps no record")
		return
	}
	var b RecordBatch
	if !decode(r, &b) || len(b.Events) > MaxBatch {
		fail(w, http.StatusBadRequest, "the body must be one JSON object with number and at most 500 events")
		return
	}
	// The attempt this runner ran, current or ended: a runner sends its
	// attempt's record until control has it all, a call that ended after
	// the attempt did included (runner/outbox.go). Each event is stored
	// once (AppendOnce), so a batch sent again stores nothing twice.
	// After the attempt ended, control holds the turn's run and its end
	// (closeOpenRuns): only a call's events are still the runner's to add
	// (late), and the rest of a batch is not stored.
	j, a, err := s.cfg.Queue.CurrentAttempt(rn.ID, r.PathValue("id"), b.Number)
	late := false
	if errors.Is(err, queue.ErrStale) {
		j, a, err = s.cfg.Queue.Ran(rn.ID, r.PathValue("id"), b.Number)
		late = true
	}
	if err != nil {
		s.queueError(w, err)
		return
	}
	turn := j.Turn
	folder := ""
	if w, ok, err := s.cfg.Record.Workspace(queue.CopyKey(j.Spec.Workspace, j.Session)); err == nil && ok {
		folder = w.Folder
	}
	// A turn on its tool's own login was recorded by the runner's gateway,
	// its plan readings too; control's relay never saw it (own.go). Read
	// from what the attempt's start decided, never decided again.
	own := a.OwnLogin
	evs := make([]event.Event, 0, len(b.Events))
	for _, raw := range b.Events {
		var e event.Event
		// A probe of the run has no turn and names the run instead
		// (event.Event Run): the job's turn either way.
		if json.Unmarshal(raw, &e) != nil || e.ID == "" || e.Kind == "" || len(e.Kind) > 64 || turn == "" || e.Session == "" ||
			(e.Turn != turn && (e.Turn != "" || e.Run != turn || !e.Probe)) {
			fail(w, http.StatusBadRequest, "every event needs an id, a kind, a session, and the job's turn as turn, or as run on a probe")
			return
		}
		// Only a kind a runner writes for its turn is taken: anything else
		// (control's own record, a program's x.* kinds, a kind added later)
		// is refused until it is listed in RunnerKinds.
		if !RunnerKinds[e.Kind] && !(own && e.Kind == event.PlanUsage) {
			fail(w, http.StatusBadRequest, string(e.Kind)+" is not an event a runner sends")
			return
		}
		if e.Kind == event.PlanUsage {
			// The runner's reading of its own login: control names the
			// runner, and no connect of its own is the reading's.
			if e.Plan == nil || !harness.AccountShape(e.Plan.Account) {
				fail(w, http.StatusBadRequest, "a plan.usage needs plan, and its account is absent or 64 hex digits")
				return
			}
			p := *e.Plan
			p.Runner, p.Connection = rn.ID, ""
			e.Plan = &p
		}
		if late && e.Exchange == "" {
			continue
		}
		e.Seq, e.Folder = 0, ""
		if e.Kind == event.TurnStarted || e.Kind == event.RunStarted {
			e.Folder = folder
		}
		evs = append(evs, e)
	}
	// One rule: every event is of the session control assigned the job.
	// A turn job's is its session; a review's is the one control named
	// when it made the job (Links.ReviewSession), never one the runner
	// names. Both are fixed when the job is made, so the check needs no
	// lock with the append. Any other job has no record to send.
	assigned := assignedSession(j)
	for _, e := range evs {
		if assigned == "" || e.Session != assigned {
			fail(w, http.StatusBadRequest, "every event must be of the session control assigned the attempt's job")
			return
		}
	}
	// One rule binds every runner-written approval to the attempt that raised it:
	// control rewrites its id to <attempt>-<id> scoped to THIS authenticated
	// attempt (the path value, not anything in the event), whatever the runner
	// sent. So a forged or foreign id lands owned by the sender's own attempt,
	// not the one it named, and two attempts never share an id — cross-turn
	// allow or refuse, and duplicate-id reuse, are impossible by construction,
	// with no ownership lookup and no uniqueness check. Binding (not rejecting)
	// also keeps a legacy protocol-5 runner working: its raw ids are scoped
	// rather than refused, so its batch — the approval AND its run.ended —
	// is stored. A runner still never records an allow: a person's allow is
	// control's own, through the client API.
	attemptID := r.PathValue("id")
	for i := range evs {
		e := &evs[i]
		if e.Kind != event.ApprovalRequested && e.Kind != event.ApprovalDecided {
			continue
		}
		if e.Kind == event.ApprovalDecided && approvalAllowed(e.Text) {
			fail(w, http.StatusBadRequest, "a runner may not record an allow decision; a person allows through the approvals API")
			return
		}
		e.Approval = scopeToAttempt(attemptID, e.Approval)
	}
	n := 0
	for _, e := range evs {
		// The turn's end is stored after the calls the relay carried for it
		// are: a reader that sees the end sees all of them. One the relay
		// could not confirm leaves the turn marked unsettled, as the runner
		// marks one its own gateway could not.
		if e.Kind == event.RunEnded && e.Turn != "" && !s.settle(e.Session, e.Turn) {
			e.Unsettled = true
		}
		stored, err := s.cfg.Record.AppendOnce(e)
		if err != nil {
			s.internal(w)
			return
		}
		if stored {
			n++
		}
		// A note the turn was given is delivered once its context.added is
		// in the record (queue/notes.go), whether this batch or an earlier
		// one stored it, so a batch sent again marks nothing new.
		if ids := event.NotesGiven(e); len(ids) > 0 {
			if err := s.cfg.Queue.NotesDelivered(j.Team, e.Session, e.Turn, ids); err != nil {
				s.internal(w)
				return
			}
		}
	}
	writeJSON(w, http.StatusOK, RecordAck{Stored: n})
}

// RunnerLostText is what the person reads when a turn's runner stopped
// answering mid-turn, so the turn ended with no result: plain words that say
// what to do next (his call, 2026-11-23).
const RunnerLostText = "The runner stopped answering; send the turn again."

// CloseLost stores run.ended, unsettled, for each hold the record has
// open whose turn's attempt lease ran out. Its runner stopped
// during the turn, so nothing else closes it: the cockpit would show the
// turn running, and the session would take no next turn. A turn whose
// attempt ended by a finish has its open runs closed by the finisher, before
// the job ends (closeOpenRuns): between the two, every run control saw start
// ends there. It is what store.CloseStaleHolds does at start for an engine's
// own turns.
func CloseLost(q *queue.Queue, st *store.Store, now time.Time) (int, error) {
	holds, err := st.OpenHolds(st.Last())
	if err != nil || len(holds) == 0 {
		return 0, err
	}
	var turns []string
	for _, h := range holds {
		if h.Turn != "" {
			turns = append(turns, h.Turn)
		}
	}
	lost, err := q.Lost(turns)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, h := range holds {
		if !lost[h.Turn] {
			continue
		}
		if _, _, err := st.Append(event.Event{ID: queue.NewID("evt_"), Kind: event.RunEnded, Time: now,
			Session: h.Session, Turn: h.Turn, Hold: h.Hold, Unsettled: true, State: store.TurnFailed,
			Error: RunnerLostText}); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
