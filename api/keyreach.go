package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/settings"
)

const keyReachRefused = "a Copy or Sandbox key reaches only its own work within its policy; it cannot apply, administer, answer approvals, manage keys or browse or make machine folders"

// keyLimits gives an OwnOnly key the existing grant primitive's reach. No
// home copy: its roots are the creations naming its key, and the work those
// workspaces and sessions made. Nothing is inherited from noLimits.
// As in Kubernetes authorization, action and place decide a request; here
// the record supplies the place's provenance, and policy.Within its mode.
// https://kubernetes.io/docs/reference/access-authn-authz/authorization/
type keyLimits struct {
	a *API
	g run.Grant
}

var _ limits = keyLimits{}

func (keyLimits) route(rt *route, _ settings.Policy) string {
	if rt.action == run.ActApply || rt.at == atMachine || rt.at == atApprovals {
		return keyReachRefused
	}
	return ""
}
func (keyLimits) refusal() string                                        { return keyReachRefused }
func (keyLimits) gated() bool                                            { return false }
func (keyLimits) home(*API, http.ResponseWriter) (ids.WorkspaceID, bool) { return "", true }
func (l keyLimits) machines(a *API) (machineReach, error) {
	m := machineReach{register: true, byMachine: map[string]map[string]bool{}}
	all, err := a.cfg.Store.Workspaces()
	if err != nil {
		return m, err
	}
	for _, ws := range all {
		ok, err := l.Holds(run.ActRead, run.InWorkspace(ids.WorkspaceID(ws.ID)))
		if err != nil {
			return m, err
		}
		if !ok {
			continue
		}
		if m.byMachine[ws.Machine] == nil {
			m.byMachine[ws.Machine] = map[string]bool{}
		}
		for _, f := range ws.Folders {
			m.byMachine[ws.Machine][f.FolderRef] = true
		}
	}
	return m, nil
}

func (l keyLimits) Holds(act run.Action, where run.Where) (bool, error) {
	if where.Every() || act == run.ActApply {
		return false, nil
	}
	ws := where.Workspace
	if ws == "" {
		var found bool
		var err error
		ws, found, err = l.a.workspaceOf(where.Session)
		if err != nil || !found {
			// workspaceOf includes legacy sessions known only by events.
			// Only absent sessions pass to the handler's shape/404 check,
			// and never for a read: a stream opened on a session that does
			// not exist yet would carry what is recorded there later
			// (GET /api/v0/events checks reach once, when it opens).
			return err == nil && act != run.ActRead, err
		}
	}
	w, _, _, found, err := l.a.workspaceOrPending(ws)
	if err != nil || !found {
		// A session with a dangling workspace is not an absent session.
		return where.Session == "" && err == nil, err
	}
	if !policy.Of(w.Mode).Within(l.g.Policy) {
		return false, nil
	}
	return l.owns(ws)
}

// owns walks creation records, never turns' mutable state or a gateway's
// memory. A workspace's origin names its making session, whose creation
// names its opening key or its workspace. Missing/old provenance grants
// nothing. A malformed cycle ends outside the reach.
func (l keyLimits) owns(ws ids.WorkspaceID) (bool, error) {
	seen := map[ids.WorkspaceID]bool{}
	for ws != "" && !seen[ws] {
		seen[ws] = true
		e, found, err := l.a.cfg.Store.Creation(event.WorkspaceCreated, string(ws))
		if err != nil {
			return false, err
		}
		if !found {
			_, check, _, _, found, err := l.a.pendingWorkspace(ws)
			if err != nil || !found {
				return false, err
			}
			j, err := l.a.cfg.Queue.Get(queue.DefaultTeam, check)
			if err != nil {
				return false, err
			}
			if err := json.Unmarshal(j.Spec.MakeWorkspace, &e); err != nil {
				return false, err
			}
		}
		if e.KeyID == l.g.KeyID {
			return true, nil
		}
		if e.Origin == nil || e.Origin.Session == "" {
			return false, nil
		}
		s, found, err := l.a.cfg.Store.Creation(event.SessionCreated, e.Origin.Session)
		if err != nil || !found {
			return false, err
		}
		if s.KeyID == l.g.KeyID {
			return true, nil
		}
		ws = ids.WorkspaceID(s.Workspace)
	}
	return false, nil
}

func (l keyLimits) at(w http.ResponseWriter, act run.Action, where run.Where) bool {
	ok, err := l.Holds(act, where)
	if err != nil {
		l.a.internal(w)
	} else if !ok {
		writeError(w, http.StatusForbidden, keyReachRefused)
	}
	return err == nil && ok
}

func (l keyLimits) ask(_ *API, w http.ResponseWriter, _ settings.Policy, body *TurnRequest) (queue.Links, bool) {
	return queue.Links{}, l.at(w, run.ActRun, run.InSession(body.Session))
}
func (l keyLimits) watch(_ *API, w http.ResponseWriter, body *OnRequest) (string, queue.Maker, bool, bool) {
	if body.Session == "" {
		writeError(w, http.StatusBadRequest, "session is required: where to deliver the replies")
		return "", queue.Maker{}, false, false
	}
	ok := l.at(w, run.ActRead, run.InSession(body.Filter.Session)) && l.at(w, run.ActRun, run.InSession(body.Session))
	return body.Session, queue.Maker{Key: l.g.KeyID}, false, ok
}

// An on can be removed only if both its source and its destination could
// be registered now. Internal one-turn ons have no public registration.
func (l keyLimits) on(on queue.On) (bool, error) {
	if !queue.Delivers(on.Event) || on.Filter.Session == "" {
		return false, nil
	}
	for _, s := range []string{on.Filter.Session, on.Session} {
		_, found, err := l.a.workspaceOf(s)
		if err != nil || !found {
			return false, err
		}
		ok, err := l.Holds(run.ActRun, run.InSession(s))
		if err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}
func (l keyLimits) removeOn(a *API, w http.ResponseWriter, id string) bool {
	on, err := a.cfg.Queue.GetOn(queue.DefaultTeam, id)
	if errors.Is(err, queue.ErrNotFound) {
		writeError(w, http.StatusNotFound, noOn)
		return false
	}
	if err != nil {
		a.internal(w)
		return false
	}
	ok, err := l.on(on)
	if err != nil {
		a.internal(w)
	} else if !ok {
		writeError(w, http.StatusForbidden, keyReachRefused)
	}
	return err == nil && ok
}

func (l keyLimits) makes(_ *API, w http.ResponseWriter, body *WorkspaceRequest) bool {
	if body.Mode == "" && body.Sandbox == nil {
		body.Mode = l.g.Policy.Mode
	}
	if !policy.Of(body.mode()).Within(l.g.Policy) {
		writeError(w, http.StatusForbidden, keyReachRefused)
		return false
	}
	return true
}

// mayAt is the body/reply counterpart of the route door. Replayed creates
// ask it before exposing a resource or changing its bound agent or ons.
func (a *API) mayAt(w http.ResponseWriter, c *caller, act run.Action, where run.Where) bool {
	ok, err := c.May(act, where)
	var why *refusal
	switch {
	case errors.As(err, &why):
		writeError(w, http.StatusForbidden, why.msg)
	case err != nil:
		a.internal(w)
	case !ok:
		msg := turnSessionRefused
		if act == run.ActSessionCreate {
			msg = turnWorkspaceRefused
		}
		if c.KeyID != "" && policy.LimitsOf(c.Policy).OwnOnly {
			msg = keyReachRefused
		}
		writeError(w, http.StatusForbidden, msg)
	}
	return err == nil && ok
}
