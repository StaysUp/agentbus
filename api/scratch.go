package api

// A first turn with no folder (POST /api/v0/turns with agent and prompt alone).
// Its session has no workspace: its turns run in scratch, a folder its runner
// makes, on the runner that takes the first of them (queue/scratch.go).

import (
	"net/http"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// turnUnboxedRefused: a turn in a copy asked an agent that runs with no box to
// work in a session with no folder. A copy's promise is that the person's folder
// changes only by an apply, and a turn with no box can write it (queue/box.go).
const turnUnboxedRefused = "a turn that works in a copy cannot ask an agent that runs with no box (box: none) to work in a session with no folder: " +
	"with no box it could write past the copy. Ask an agent that runs in the box, or ask the person"

// NoWorkspace answers a turn of a session with no folder that asks for a copy of
// its own work: there is none to take, and nothing was made.
type NoWorkspace struct{}

// scratchPlace is where a session with no folder works, as a workspace the
// checks of a session's place read: its id is the owner's, the session whose
// scratch it is, and its mode is copy's, since its turns put work only in their
// own line (queue.TurnMode). It is never stored, and no route shows it.
func scratchPlace(owner ids.SessionID) store.Workspace {
	return store.Workspace{ID: string(owner), Sandbox: true, Mode: store.ModeCopy}
}

// place is workspaceOrPending for every place a session's turns run in: a
// workspace, one still being made, or a scratch. scratch is the session whose
// scratch it is, "" for a workspace.
func (a *API) place(ws ids.WorkspaceID) (w store.Workspace, scratch ids.SessionID, check, refused string, found bool, err error) {
	w, check, refused, found, err = a.workspaceOrPending(ws)
	if err != nil || found {
		return w, "", check, refused, found, err
	}
	owner, ok, err := a.cfg.Store.ScratchAt(ws)
	if err != nil || !ok {
		return w, "", "", "", false, err
	}
	return scratchPlace(owner), owner, "", "", true, nil
}

// placeOn puts a turn job of spec in the place w: its workspace, or the scratch
// of owner when owner is set.
func placeOn(spec *queue.Spec, w store.Workspace, owner ids.SessionID) {
	spec.Workspace = ids.WorkspaceID(w.ID)
	if owner != "" {
		spec.Scratch = owner
		return
	}
	spec.FolderRef, spec.Folders, spec.Machine = w.FolderRef, Places(w), w.Machine
	spec.Isolate, spec.Fork, spec.Asked = w.Sandbox, ForkOf(w), w.Asked
}

// planScratch plans the session a first turn an API key sends with no folder
// opens: it has a scratch of its own. One a turn sends opens where the turn
// works (openSession).
func (a *API) planScratch(w http.ResponseWriter, c *caller, body SessionRequest, own agents.Agent, plan *sessionPlan, done func(CreateSessionResponse)) {
	// The empty part was the asker's session: it stays, so a request sent
	// before an upgrade matches its retry after it.
	hash := requestHash("scratch", "", "agent="+string(body.Agent))
	id := queue.NewID("")
	if body.IdempotencyKey != "" {
		// From the key, as openSession's plan: two sends plan one session.
		id = requestHash("turn session", body.IdempotencyKey, hash)[:16]
	}
	a.planSession(w, c, body, &own, nil, hash, id, plan, func() (event.Event, bool) {
		owner := ids.SessionID(id)
		plan.workspace, plan.scratch = scratchPlace(owner), owner
		// A timer made in a turn says so here, or a session its due turn opens
		// would leave the copy that turn was held to (store.UnderCopy).
		var from *event.Origin
		if l, ok := c.limits.(timerLimits); ok {
			from = l.origin()
		}
		return event.Event{ID: "sc_" + id, Kind: event.SessionCreated, Time: a.cfg.Now().UTC(), Session: id, Workspace: id, Origin: from}, true
	}, done)
}

// mayAskUnboxed holds a turn token's turn into scratch to the promise of the
// copy it was asked from, however far up (turnUnboxedRefused), and has answered
// 403 when it says no. A scratch asked for from a copy is held too, or its boxed
// agent could ask the one with no box in its place. A turn AgentBus queues itself
// is held where its agent is read (sessionAgentOf in cmd/agentbus).
func (a *API) mayAskUnboxed(w http.ResponseWriter, c *caller, scratch ids.SessionID, ag agents.Agent) bool {
	l, ok := c.limits.(agentLimits)
	if !ok || scratch == "" || ag.Box != policy.BoxNone {
		return true
	}
	from, err := a.cfg.Store.UnderCopy(l.g.Session)
	switch {
	case err != nil:
		a.internal(w)
		return false
	case from:
		writeError(w, http.StatusForbidden, turnUnboxedRefused)
		return false
	}
	return true
}
