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

// scratchPlace is where a session with no folder works, as a workspace the
// checks of a session's place read: its id is the owner's, the session whose
// scratch it is, and its mode is copy's, since its turns put work only in their
// own line (queue.TurnMode). It is never stored. A turn that asks for a copy of its own
// work is answered it (createForkWorkspace), and no other route shows it.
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

// planScratch plans the session a first turn with no folder opens. Asked by a
// turn whose own session has no folder, it shares that session's scratch, and
// so its line and its runner; any other has a scratch of its own.
func (a *API) planScratch(w http.ResponseWriter, c *caller, body SessionRequest, own agents.Agent, plan *sessionPlan, done func(CreateSessionResponse)) {
	asker := c.origin()
	askerSession := ""
	var owner ids.SessionID
	if asker != nil {
		askerSession = asker.Session
		var err error
		if owner, _, err = a.cfg.Store.ScratchOf(ids.SessionID(askerSession)); err != nil {
			a.internal(w)
			return
		}
	}
	hash := requestHash("scratch", askerSession, "agent="+string(body.Agent))
	id := queue.NewID("")
	if body.IdempotencyKey != "" {
		// From the key, as openSession's plan: two sends plan one session.
		id = requestHash("turn session", body.IdempotencyKey, hash)[:16]
	}
	a.planSession(w, c, body, &own, asker, hash, id, plan, func() (event.Event, bool) {
		if owner == "" {
			owner = ids.SessionID(id)
		}
		plan.workspace, plan.scratch = scratchPlace(owner), owner
		return event.Event{ID: "sc_" + id, Kind: event.SessionCreated, Time: a.cfg.Now().UTC(), Session: id, Workspace: string(owner), Origin: asker}, true
	}, done)
}

// mayAskUnboxed holds a turn token's turn into scratch to the promise of the
// copy it was asked from, however far up (turnUnboxedRefused), and has answered
// 403 when it says no. A scratch asked for from a copy is held too, or its boxed
// agent could ask the one with no box in its place.
func (a *API) mayAskUnboxed(w http.ResponseWriter, c *caller, scratch ids.SessionID, ag agents.Agent) bool {
	l, ok := c.limits.(agentLimits)
	if !ok || scratch == "" || ag.Box != policy.BoxNone {
		return true
	}
	from, err := a.fromACopy(l.g.Session)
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

// fromACopy says session, or one above it that asked for it, works in a copy.
func (a *API) fromACopy(session string) (bool, error) {
	seen := map[string]bool{}
	for s := session; s != "" && !seen[s]; {
		seen[s] = true
		at, found, err := a.workspaceOf(s)
		if err != nil {
			return false, err
		}
		if found {
			w, scratch, _, _, _, err := a.place(at)
			if err != nil {
				return false, err
			}
			if scratch == "" && w.Sandbox {
				return true, nil
			}
		}
		if s, _, err = a.cfg.Store.SessionAsker(s); err != nil {
			return false, err
		}
	}
	return false, nil
}
