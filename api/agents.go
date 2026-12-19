package api

// /api/v0/agents: the saved agents. An agent is a harness, how it reaches its
// model, the model and a name; a turn names one by id.

import (
	"errors"
	"net/http"
	"time"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/store"
)

// AgentList is the answer to GET /api/v0/agents.
type AgentList struct {
	Agents []SavedAgent `json:"agents"`
}

// SavedAgent is one saved agent, as the API sends it (agents.Agent). Whether
// its key is set is answered by GET /api/v0/subscriptions (api_keys for a
// stored key, env_keys for an openrouter agent's key_env), not carried here.
type SavedAgent struct {
	ID          ids.AgentID `json:"id" doc:"The agent's id. A session's first turn names it in agent, and the session's turns all run on it."`
	Name        string      `json:"name" doc:"What the person calls it, such as Claude Code · sonnet. Unique, ignoring case."`
	Description string      `json:"description,omitempty" doc:"What the agent is for, in a few words. Absent when none was given."`
	Owner       event.Owner `json:"owner" doc:"Whose authority and subscription the agent uses: today the person who owns this record (kind person, and the id events carry in for)."`
	Harness     string      `json:"harness" doc:"The program that runs the agent's loop."`
	Access      string      `json:"access" doc:"How the harness reaches its model: subscription (the tool's own login on the machine that runs the turn), openrouter (the key set in Settings, or else one from an environment variable) api (the vendor's API key set in Settings), or a provider: xai (the xAI API key set in Settings)."`
	Model       string      `json:"model,omitempty" doc:"The model, passed as --model. Absent: the harness's own default."`
	KeyEnv      string      `json:"key_env,omitempty" doc:"For openrouter: the name of the environment variable, where control runs, that holds the key while no key is set in Settings. GET /api/v0/subscriptions env_keys says whether it is set. Never the key."`
	Mode        string      `json:"mode" doc:"What the agent may do, and every session of it: direct (acts as you: works where it is pointed, the folder as it is too, and may apply), copy (works in its own copy; you apply) or sandbox (its own copy, under the permission rules, which decide what it may run and reach). A copy or sandbox agent always works in a copy, and a sandbox agent in a sandbox workspace: a turn of it in a workspace that gives more room (one that works in the folder as it is, or a copy one for a sandbox agent) is refused with 409. Whoever opens a session never picks it. An agent saved before 0.6.15 took the mode of its latest session, or copy when it had none."`
	Created     time.Time   `json:"created"`
	Updated     time.Time   `json:"updated"`
	// Spent is read from the record (store.Snapshot.Spent), only on the GET
	// answers: a save answers the agent as saved.
	Spent *store.AgentSpent `json:"spent,omitempty" doc:"Only on GET /api/v0/agents and GET /api/v0/agents/{id}: what the agent's turns cost, summed over every session it started turns in, read from the record at request time. A turn on no saved agent (asked by harness name, or a command line) is in no agent's spent, so the agents' sums can add up to less than every session's cost. Absent on the answer to a save, and for a caller whose reach does not hold every workspace, such as a Copy or Sandbox turn's token: spent sums every session, and such a caller reads only some. A Direct turn's token reaches every workspace, so it gets spent, as it gets every session from GET /api/v0/sessions."`
}

// AgentRequest is the body of PUT /api/v0/agents/{id}. Leaving mode out, or
// sending "" or null, keeps the agent's mode.
type AgentRequest agents.Fields

// NewAgent is the body of POST /api/v0/agents: the same fields, with mode
// required.
type NewAgent agents.Fields

const (
	noAgents    = "this service keeps no saved agents"
	noAgent     = "no such agent"
	badNewAgent = "the body must be one JSON object with name, harness, access and mode, and optionally model, key_env and description"
	badAgent    = "the body must be one JSON object with name, harness and access, and optionally model, key_env, description and mode"
	tooManyAgs  = "too many agents; remove some first"
)

func (a *API) saved(ag agents.Agent) SavedAgent {
	return SavedAgent{ID: ag.ID, Name: ag.Name, Description: ag.Description, Owner: ag.Owner, Harness: ag.Harness, Access: ag.Access, Model: ag.Model,
		KeyEnv: ag.KeyEnv, Mode: ag.Mode, Created: ag.Created, Updated: ag.Updated}
}

func (a *API) listSaved(w http.ResponseWriter, r *http.Request) {
	if !noBody(w, r) {
		return
	}
	if a.cfg.Agents == nil {
		writeJSON(w, http.StatusOK, AgentList{[]SavedAgent{}})
		return
	}
	snap, ok := a.spentFor(w, r)
	if !ok {
		return
	}
	list := a.cfg.Agents.List()
	out := make([]SavedAgent, 0, len(list))
	for _, ag := range list {
		out = append(out, withSpent(a.saved(ag), snap))
	}
	writeJSON(w, http.StatusOK, AgentList{out})
}

func (a *API) getSaved(w http.ResponseWriter, r *http.Request, id string) {
	if !noBody(w, r) {
		return
	}
	if a.cfg.Agents == nil {
		writeError(w, http.StatusNotFound, noAgents)
		return
	}
	ag, err := a.cfg.Agents.Get(ids.AgentID(id))
	if err != nil {
		writeError(w, http.StatusNotFound, noAgent)
		return
	}
	snap, ok := a.spentFor(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, withSpent(a.saved(ag), snap))
}

// spentFor is the snapshot the agents' spent is read from, or nil when r's
// caller does not read every workspace: spent sums every session, so a caller
// whose reach holds only some, such as a Copy or Sandbox turn's token, gets
// the agents without it (O2.3, as GET /api/v0/sessions leaves out what its
// reach does not hold). A Direct turn's token reaches every workspace and
// gets it. ok is false once it has answered a failed read.
func (a *API) spentFor(w http.ResponseWriter, r *http.Request) (*store.Snapshot, bool) {
	if !callerOf(r).everywhere(run.ActRead) {
		return nil, true
	}
	snap, err := a.cfg.Store.Snapshot()
	if err != nil {
		a.internal(w)
		return nil, false
	}
	return &snap, true
}

// withSpent is s with what its agent spent as of snap; s as it is for a nil
// snap.
func withSpent(s SavedAgent, snap *store.Snapshot) SavedAgent {
	if snap == nil {
		return s
	}
	sp := snap.Spent(s.ID)
	s.Spent = &sp
	return s
}

func (a *API) createSaved(w http.ResponseWriter, r *http.Request) {
	if a.cfg.Agents == nil {
		writeError(w, http.StatusNotFound, noAgents)
		return
	}
	var f NewAgent
	if !decodeObject(r, &f) {
		writeError(w, http.StatusBadRequest, badNewAgent)
		return
	}
	var ag agents.Agent
	err := a.withLive(r, func() error {
		var err error
		ag, err = a.cfg.Agents.As(actorOf(r)).Create(agents.Fields(f))
		return err
	})
	if a.agentFailed(w, err) {
		return
	}
	writeJSON(w, http.StatusCreated, a.saved(ag))
}

func (a *API) updateSaved(w http.ResponseWriter, r *http.Request, id string) {
	if a.cfg.Agents == nil {
		writeError(w, http.StatusNotFound, noAgents)
		return
	}
	var f AgentRequest
	if !decodeObject(r, &f) {
		writeError(w, http.StatusBadRequest, badAgent)
		return
	}
	var ag agents.Agent
	err := a.withLive(r, func() error {
		var err error
		ag, err = a.cfg.Agents.As(actorOf(r)).Update(ids.AgentID(id), agents.Fields(f))
		return err
	})
	if a.agentFailed(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, a.saved(ag))
}

func (a *API) removeSaved(w http.ResponseWriter, r *http.Request, id string) {
	if !noBody(w, r) {
		return
	}
	if a.cfg.Agents == nil {
		writeError(w, http.StatusNotFound, noAgents)
		return
	}
	err := a.withLive(r, func() error {
		return a.cfg.Agents.As(actorOf(r)).Remove(ids.AgentID(id))
	})
	if a.agentFailed(w, err) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// agentFailed answers err, if there is one, and says whether it did.
func (a *API) agentFailed(w http.ResponseWriter, err error) bool {
	if writeRevoked(w, err) {
		return true
	}
	var bad *agents.Invalid
	switch {
	case err == nil:
		return false
	case errors.As(err, &bad):
		writeError(w, http.StatusBadRequest, bad.Why)
	case errors.Is(err, agents.ErrNotFound):
		writeError(w, http.StatusNotFound, noAgent)
	case errors.Is(err, agents.ErrFull):
		writeError(w, http.StatusConflict, tooManyAgs)
	default:
		a.internal(w)
	}
	return true
}
