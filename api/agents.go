package api

// /api/v0/agents: the saved agents. An agent is a harness, how it reaches its
// model, the model and a name; a turn names one by id.

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/packages"
	"github.com/staysup/agentbus/queue"
)

// AgentList is the answer to GET /api/v0/agents.
type AgentList struct {
	Agents []SavedAgent `json:"agents"`
}

// SavedAgent is one saved agent, as the API sends it (agents.Agent). Whether
// its key is set is answered by GET /api/v0/subscriptions (api_keys for a
// stored key, env_keys for an openrouter agent's key_env), not carried here.
type SavedAgent struct {
	ID          ids.AgentID       `json:"id" doc:"The agent's id. A session's first turn names it in agent, and the session's turns all run on it."`
	Name        string            `json:"name" doc:"What the person calls it, such as Claude Code · sonnet. Unique, ignoring case."`
	Description string            `json:"description,omitempty" doc:"The agent's role: a first line that says what it is for, then, after a blank line, the role text, at most 16 KiB. A claude or codex turn is told it whole, in the instructions it gets; opencode and agy turns get no instructions. Absent when none was given."`
	Owner       event.Owner       `json:"owner" doc:"Whose authority and subscription the agent uses: today the person who owns this record (kind person, and the id events carry in for)."`
	Harness     string            `json:"harness" doc:"The program that runs the agent's loop."`
	Access      string            `json:"access" doc:"How the harness reaches its model: subscription (the tool's own login on the machine that runs the turn), openrouter (the OpenRouter key, the secret model/openrouter), api (the vendor's API key, the secret model/<name>), or a provider: xai (the xAI API key, the secret model/xai). Each key is set with PUT /api/v0/secrets/model/<name>."`
	Model       string            `json:"model,omitempty" doc:"The model, passed as --model. Absent: the harness's own default."`
	KeyEnv      string            `json:"key_env,omitempty" doc:"For openrouter: the name of the variable the agent's CLI reads its key from. It holds only a placeholder: control's relay adds the key, the secret model/openrouter. Control reads no key from its environment. Never the key."`
	KeyID       string            `json:"key_id" doc:"The id of the agent's own key, made with it: its turns act with it. It has no value, and GET /api/v0/keys lists it. Revoking it, or a key above it, ends the agent's work: it takes no new turn. Removing the agent ends it, and every key and agent made below it."`
	From        *event.PackageRef `json:"from,omitempty" doc:"The package the agent was made from: its name and version, kept as made and read-only. Absent for an agent made without one. Nothing reads it when a turn runs: the agent's own fields are the whole agent."`
	Mode        string            `json:"mode" doc:"What the agent may do, and every session of it: direct (acts as you: works where it is pointed, the folder as it is too, and may apply), copy (works in its own copy; you apply) or sandbox (its own copy, under the permission rules, which decide what it may run and reach). A copy or sandbox agent always works in a copy, and a sandbox agent in a sandbox workspace: a turn of it in a workspace that gives more room (one that works in the folder as it is, or a copy one for a sandbox agent) is refused with 409. Whoever opens a session never picks it."`
	Home        string            `json:"home" doc:"Whose setup the agent's harness reads: person (the person's own config folder, as before) or agent (a config folder of the agent's own on each machine that runs it, kept across its sessions, with only the tool's login shared: the local login, at its default place on that machine only, so a CODEX_HOME of the person's own is not reached). Set when the agent is created, and fixed after."`
	Created     time.Time         `json:"created"`
	Updated     time.Time         `json:"updated"`
}

// AgentRequest is the body of PUT /api/v0/agents/{id}. Leaving mode out, or
// sending "" or null, keeps the agent's mode.
type AgentRequest agents.Fields

// NewAgent is the body of POST /api/v0/agents: the same fields, with mode
// required, or from and with to start from a package, with the body's own
// fields over the package's.
type NewAgent struct {
	agents.Fields
	From *PackageFrom               `json:"from,omitempty" doc:"Start from this agent package (GET /api/v0/packages?kind=agent): control fills the agent's fields from the package's spec and with, then lays this body's own fields over them, and saves it as any create. name, harness, access and mode may then be left out where the package gives them. The reply keeps from."`
	With map[string]json.RawMessage `json:"with,omitempty" doc:"With from: the package's inputs by name, each a string. An input the package does not have, one not a string or not in its enum, and a required one missing are refused with 400 naming with.<name>."`
}

const (
	noAgents    = "this service keeps no saved agents"
	noAgent     = "no such agent"
	badNewAgent = "the body must be one JSON object with name, harness, access and mode, and optionally model, key_env, description and home; or with from, optionally with, and any of those fields"
	badAgent    = "the body must be one JSON object with name, harness and access, and optionally model, key_env, description and mode"
	tooManyAgs  = "too many agents; remove some first"
	// agentMakerEnded: a running turn whose agent's key has ended makes no
	// agent, since the new agent's key would have ended with it.
	agentMakerEnded = "the key this agent's key would be made by has ended; no agent was saved"
)

func (a *API) saved(ag agents.Agent) SavedAgent {
	return SavedAgent{ID: ag.ID, Name: ag.Name, Description: ag.Description, Owner: ag.Owner, Harness: ag.Harness, Access: ag.Access, Model: ag.Model,
		KeyEnv: ag.KeyEnv, KeyID: ag.KeyID, From: ag.From, Mode: ag.Mode, Home: ag.Home, Created: ag.Created, Updated: ag.Updated}
}

func (a *API) listSaved(w http.ResponseWriter, r *http.Request) {
	if !noBody(w, r) {
		return
	}
	if a.cfg.Agents == nil {
		writeJSON(w, http.StatusOK, AgentList{[]SavedAgent{}})
		return
	}
	list := a.cfg.Agents.List()
	out := make([]SavedAgent, 0, len(list))
	for _, ag := range list {
		out = append(out, a.saved(ag))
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
	writeJSON(w, http.StatusOK, a.saved(ag))
}

func (a *API) createSaved(w http.ResponseWriter, r *http.Request) {
	if a.cfg.Agents == nil {
		writeError(w, http.StatusNotFound, noAgents)
		return
	}
	data, err := io.ReadAll(r.Body)
	var f NewAgent
	var sent map[string]json.RawMessage
	if err != nil || !decodeObjectBytes(data, &f) || json.Unmarshal(data, &sent) != nil {
		writeError(w, http.StatusBadRequest, badNewAgent)
		return
	}
	if f.From != nil {
		// Only the fields' own names: Go's decoder also takes "Name" for
		// name, which the override below would not see.
		for k := range sent {
			if !newAgentKeys[k] {
				writeError(w, http.StatusBadRequest, k+": is not a field of a new agent; the names are lowercase, such as name and key_env")
				return
			}
		}
	}
	if f.From == nil {
		if f.With != nil {
			writeError(w, http.StatusBadRequest, "with: is read only with from")
			return
		}
		a.createAgent(w, r, f.Fields, nil)
		return
	}
	p, ok := a.cfg.Packages.Get(packages.KindAgent, f.From.Package)
	if !ok {
		writeError(w, http.StatusBadRequest, "from.package: no agent package named "+strconv.Quote(f.From.Package)+"; GET /api/v0/packages?kind=agent lists them")
		return
	}
	filled, bad := packages.FillAgent(p, f.With)
	if bad != nil {
		writeError(w, http.StatusBadRequest, bad.Error())
		return
	}
	fields := over(filled.Fields, f.Fields, sent)
	// The refusal names the field where its value came from: the body, an
	// input (with.<name>), or the package's own spec.
	check := fields
	if fields.Mode == "" {
		writeError(w, http.StatusBadRequest, agents.BadMode)
		return
	}
	if field, why := agents.CheckField(&check); why != "" {
		switch in, fromInput := filled.Inputs[field]; {
		case sent[field] != nil:
			writeError(w, http.StatusBadRequest, why)
		case fromInput:
			writeError(w, http.StatusBadRequest, "with."+in+": "+why)
		default:
			writeError(w, http.StatusBadRequest, "package "+p.Package+", spec."+field+": "+why)
		}
		return
	}
	a.createAgent(w, r, fields, p.Ref())
}

// createAgent saves f as a new agent, made from the package from when it is
// not nil, and writes the reply.
func (a *API) createAgent(w http.ResponseWriter, r *http.Request, f agents.Fields, from *event.PackageRef) {
	ag, err := a.agentsAs(r).CreateFrom(f, from)
	if a.agentFailed(w, r, err) {
		return
	}
	writeJSON(w, http.StatusCreated, a.saved(ag))
}

// newAgentKeys are the JSON names of NewAgent's fields.
var newAgentKeys = map[string]bool{"name": true, "description": true, "harness": true, "access": true, "model": true,
	"key_env": true, "mode": true, "home": true, "from": true, "with": true}

// over is base with every field the body sent laid over it, by its JSON
// name in sent: a body's field wins over the package's, an empty string
// too (model "" is the harness's default; mode "" is refused as on any
// create). A null is a field not sent.
func over(base, body agents.Fields, sent map[string]json.RawMessage) agents.Fields {
	out := base
	given := func(k string) bool { v, ok := sent[k]; return ok && string(v) != "null" }
	if given("name") {
		out.Name = body.Name
	}
	if given("description") {
		out.Description = body.Description
	}
	if given("harness") {
		out.Harness = body.Harness
	}
	if given("access") {
		out.Access = body.Access
	}
	if given("model") {
		out.Model = body.Model
	}
	if given("key_env") {
		out.KeyEnv = body.KeyEnv
	}
	if given("mode") {
		out.Mode = body.Mode
	}
	if given("home") {
		out.Home = body.Home
	}
	return out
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
	ag, err := a.agentsAs(r).Update(ids.AgentID(id), agents.Fields(f))
	if a.agentFailed(w, r, err) {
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
	// Its key ends with it. The key.revoked in the record then has each machine
	// remove the agent's own home (jobs/lifecycle.go).
	err := a.agentsAs(r).Remove(ids.AgentID(id))
	if a.agentFailed(w, r, err) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// agentsAs is the saved agents, written by r's caller: a new agent's key is
// made by its key, or, for a turn, by its agent's.
func (a *API) agentsAs(r *http.Request) agents.Editor {
	return a.cfg.Agents.As(callerRef(r), actorOf(r))
}

// agentFailed answers err, if there is one, and says whether it did.
func (a *API) agentFailed(w http.ResponseWriter, r *http.Request, err error) bool {
	var bad *agents.Invalid
	switch {
	case err == nil:
		return false
	case errors.Is(err, queue.ErrMakerRevoked), errors.Is(err, queue.ErrTreeRevoked) && callerOf(r).Turn != "":
		writeError(w, http.StatusForbidden, agentMakerEnded)
	case writeRevoked(w, err):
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
