package api

// /api/v0/agents: the saved agents. An agent is a harness, how it reaches its
// model, the model and a name; a turn names one by id.

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/packages"
	"github.com/staysup/agentbus/policy"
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
	Policy      *policy.Spec      `json:"policy,omitempty" doc:"On the reply to a create: the lines its key holds, sent or its package's. GET /api/v0/keys/{key_id} reads them later."`
	From        *event.PackageRef `json:"from,omitempty" doc:"The package the agent was made from: its name, its version and what that version needs of a machine, kept as made and read-only, with source file when the package's text came with the create. Absent for an agent made without one, as releases before 0.7.8 made some. The agent's own fields say how its turns run, and from.needs where they may."`
	Mode        string            `json:"mode" doc:"Where the agent's edits land: direct (where it is pointed, the folder as it is too), or copy, which only an agent saved before 0.7.7 has. Set when the agent is created, and fixed after. In a session with no folder it changes nothing. What it may do is its key's lines' to say (key_id). A copy agent is refused on a folder with 409. Whoever opens a session never picks it."`
	Box         string            `json:"box,omitempty" doc:"none: the agent asks to run with no box where it works in the folder as it is, or in a session with no folder. Its key must allow the action box on Box::none, or each such turn ends failed and names the line. A turn in the box that starts it starts it with no box too: the asking key's startTurn on it decides whether it may. asker: each turn runs in the box when the turn that asks for it does, and as none does when that turn, or the person who asks, has none. Absent: its turns run in the box. A new agent gets none, but for the two cases POST /api/v0/agents names. The box goes in 0.7.9: from then on every agent runs without it."`
	Home        string            `json:"home" doc:"Whose setup the agent's harness reads: person (the person's own config folder, as before) or agent (a config folder of the agent's own on each machine that runs it, kept across its sessions). An agent with home agent made from 0.7.8 on has login, which says the login its turns use, and a home that holds nothing of yours: only its own memory files and no home_files. Claude Code there loads no MCP server but AgentBus's tools, none of a folder's .mcp.json; Codex and agy still load what the folder's own files name. Add an integration for a server it needs. The folder's own CLAUDE.md, AGENTS.md and .claude files still load. One saved before 0.7.8 has no login: on access subscription its turns run on a login of the home's own or end failed with the line that logs it in, and never use your own. Set when the agent is created, and fixed after."`
	Login       string            `json:"login,omitempty" doc:"For an agent whose home is its own, made from 0.7.8 on: which login its turns use, read-only. machine: the tool's own login on the machine that runs the turn, the one its user logged in there, with the tool's settings in the agent's home (Claude Code). If the tool is not logged in there, the turn ends failed, naming the tool and the machine. home: a login kept in the agent's home on each machine, which you log in there (Codex and agy; GET /api/v0/runners lists each home's line under logins). none: a key, with no login of the tool's; the turn never uses one of the machine's. Set from harness and access when the agent is made, and again when an edit changes either. Absent: an agent saved before 0.7.8, whose turns run as they always did; it never gets one."`
	Memory      map[string]string `json:"memory,omitempty" doc:"The agent's memory files, path to text, written into its home on each machine under the tool's config folder at its next turn there. Each file is given once to each home, and again only under another tool's config folder when the agent's harness changes, or in a home made anew: from then on it is the agent's, and AgentBus never overwrites it, writes it again or removes it. Only an agent with login has them. Absent: none."`
	Ready       bool              `json:"ready" doc:"Its key, and every key above it, still works, and one machine seen in the last minute has all of from.needs, and the agent's own harness; a harness that is not its own is not counted. For an agent with no from.needs, whose turns are held to none: some machine has each name its package in this release needs. True for an agent made from no package, or from one that needs nothing. It does not say whether the harness is signed in: GET /api/v0/harnesses does."`
	Why         string            `json:"why,omitempty" doc:"When not ready: why, in the words a turn on it is refused with when its key has ended, else the need that is not met, with how to meet it, in the package's own words."`
	NeedsNote   string            `json:"needs_note,omitempty" doc:"For an agent made from an older version of its package, when the package now needs a system or a version of something and the agent is not held to it: what it needs now, and how to be held to it. One sentence or two of at most 300 bytes for a person. Absent otherwise."`
	Created     time.Time         `json:"created"`
	Updated     time.Time         `json:"updated"`
	Warnings    []string          `json:"warnings,omitempty" doc:"On the reply to a create: what in its key's policy matches nothing now. On the reply to a rename: the policy lines that name the agent by its old name, and so match nothing now. On either, for an agent with box none: the line of its key that refuses it. For an agent that has the box, or its asker's, from this request: why, and that the box goes in 0.7.9."`
}

// AgentRequest is the body of PUT /api/v0/agents/{id}. Leaving mode out, or
// sending "" or null, keeps the agent's mode.
type AgentRequest agents.Fields

// NewAgent is the body of POST /api/v0/agents: the package the agent is made
// from, by name (from) or as text (file), its inputs, and the fields that go
// over the package's own.
type NewAgent struct {
	agents.Fields
	From   *PackageFrom               `json:"from,omitempty" doc:"The agent package to make it from, by name (GET /api/v0/packages?kind=agent): control fills the agent's fields from the package's spec and with, then lays this body's own fields over them. harness is the one field it does not take from the body: another than the package's is refused. The reply keeps from. This or file."`
	File   string                     `json:"file,omitempty" doc:"A package of your own to make it from, as text: a package of kind agent, in YAML or JSON, at most 64 KiB, with the check of POST /api/v0/packages/check. It is used as a package named by from is, and gives nothing more. It is not kept as a package: the agent keeps its name, its version and what it needs of a machine in from, with source file. This or from."`
	Policy *policy.Spec               `json:"policy,omitempty" doc:"What the agent's own key narrows of the key that makes the agent: allow and forbid, as POST /api/v0/keys takes them, and held to the same rule: a key above that does not cover an allow line refuses it. Its turns act with that key. Absent: the lines the package lists under needs.policy, when it lists any; else nothing, so the agent may do what its maker may. Sent, it takes the place of all of these, whole: {} keeps every line of the maker. PATCH /api/v0/keys/{key_id} changes it."`
	With   map[string]json.RawMessage `json:"with,omitempty" doc:"The package's inputs by name, each a string. An input the package does not have, one not a string or not in its enum, and a required one missing are refused with 400 naming with.<name>."`
}

// newAgentBody is NewAgent as it is read: its policy as a tree (policyOf), never
// decoded, so an empty on or a null allow is refused.
type newAgentBody struct {
	agents.Fields
	From   *PackageFrom               `json:"from"`
	File   string                     `json:"file"`
	With   map[string]json.RawMessage `json:"with"`
	Policy json.RawMessage            `json:"policy"`
}

const (
	noAgents    = "this service keeps no saved agents"
	noAgent     = "no such agent"
	badNewAgent = "the body must be one JSON object with from, a package's name, or file, a package's text, and optionally with, the package's inputs, and name, description, access, model, key_env, mode, box, home, memory and policy"
	noPackageIn = `name the package to make the agent from, such as {"from": {"package": "claude"}}; GET /api/v0/packages?kind=agent lists them. For a package of your own, send its text in file`
	twoPackages = "send from, a package's name, or file, a package's text, not both"
	badAgent    = "the body must be one JSON object with name, harness and access, and optionally model, key_env, description, mode and box"
	tooManyAgs  = "too many agents; remove some first"
)

// saved is ag as c reads it. found is onRunners and known the keys asked
// already, one of each for a whole list. An agent whose key, or one above it,
// has ended is not ready, in the words its turns are refused with: that why
// comes first, as a send meets it before any machine.
func (a *API) saved(c *caller, ag agents.Agent, found func() (machinesNow, error), known map[string]error) SavedAgent {
	list, note := a.needsOfAgent(ag)
	_, why := a.needsNow(c, packages.Package{Needs: &packages.Needs{Runner: list}}, nil, found)
	if ended, err := a.agentKeyEnded(ag.KeyID, known); err == nil && ended != nil {
		why = a.endedWhy(c, ended) + keyEndedSo
	}
	return SavedAgent{Ready: why == "", Why: why, NeedsNote: note, ID: ag.ID, Name: ag.Name, Description: ag.Description, Owner: ag.Owner, Harness: ag.Harness, Access: ag.Access, Model: ag.Model,
		KeyEnv: ag.KeyEnv, KeyID: ag.KeyID, From: ag.From, Mode: ag.Mode, Box: ag.Box, Home: ag.Home, Login: ag.Login, Memory: ag.Memory, Created: ag.Created, Updated: ag.Updated}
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
	out, found, known := make([]SavedAgent, 0, len(list)), a.onRunners(), map[string]error{}
	c := callerOf(r)
	for _, ag := range list {
		// One the caller's policy may not read is left out.
		if c.keeps("listAgents", agentNamed(ag)) {
			out = append(out, a.saved(c, ag, found, known))
		}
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
	writeJSON(w, http.StatusOK, a.saved(callerOf(r), ag, a.onRunners(), map[string]error{}))
}

func (a *API) createSaved(w http.ResponseWriter, r *http.Request) {
	if a.cfg.Agents == nil {
		writeError(w, http.StatusNotFound, noAgents)
		return
	}
	data, err := io.ReadAll(r.Body)
	var f newAgentBody
	var sent map[string]json.RawMessage
	if err != nil || !decodeObjectBytes(data, &f) || json.Unmarshal(data, &sent) != nil {
		writeError(w, http.StatusBadRequest, badNewAgent)
		return
	}
	// Only the fields' own names: Go's decoder also takes "Name" for name,
	// which the override below would not see.
	for k := range sent {
		if !newAgentKeys[k] {
			writeError(w, http.StatusBadRequest, k+": is not a field of a new agent; the names are lowercase, such as name and key_env")
			return
		}
	}
	p, bad := a.agentPackage(f, sent)
	if bad != nil {
		writeError(w, http.StatusBadRequest, bad.Error())
		return
	}
	var lines policy.Spec
	said := f.Policy != nil // the lines are the maker's own word, or its package's
	if said {
		var msg string
		if lines, msg = policyOf(f.Policy); msg != "" {
			writeError(w, http.StatusBadRequest, msg)
			return
		}
	}
	filled, bad := packages.FillAgent(p, f.With)
	if bad != nil {
		writeError(w, http.StatusBadRequest, bad.Error())
		return
	}
	fields := over(filled.Fields, f.Fields, sent)
	if fields.Harness != filled.Fields.Harness {
		writeError(w, http.StatusBadRequest, a.otherHarness(p, filled, fields.Harness))
		return
	}
	// A policy the body sent wins over the package's, whole, as any field does.
	if !said && p.Needs != nil && p.Needs.Policy != nil {
		lines = p.Lines()
	}
	// The refusal names the field where its value came from: the body, an
	// input (with.<name>), or the package's own spec.
	check := fields
	if fields.Mode == "" {
		why := agents.BadMode
		if sent["mode"] == nil {
			why = agents.PackageNoMode(p.Package)
		}
		writeError(w, http.StatusBadRequest, why)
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
	a.createAgent(w, r, fields, p.Ref(), lines)
}

// agentPackage is the package f makes its agent from. An agent has one always:
// what its turns need of a machine is the package's to say. A body that has both
// names in sent is refused whatever they hold, an empty one too.
func (a *API) agentPackage(f newAgentBody, sent map[string]json.RawMessage) (packages.Package, *packages.Refusal) {
	_, from := sent["from"]
	_, file := sent["file"]
	switch {
	case from && file:
		return packages.Package{}, &packages.Refusal{Why: twoPackages}
	case f.From != nil:
		p, ok := a.cfg.Packages.Get(packages.KindAgent, f.From.Package)
		if !ok {
			return p, &packages.Refusal{Field: "from.package", Why: "no agent package named " + strconv.Quote(f.From.Package) + "; GET /api/v0/packages?kind=agent lists them"}
		}
		return p, nil
	case f.File != "":
		p, bad := packages.File(f.File, packages.KindAgent)
		if bad != nil {
			return p, &packages.Refusal{Field: "file", Why: bad.Error()}
		}
		p.Source = packages.SourceFile
		return p, nil
	}
	return packages.Package{}, &packages.Refusal{Why: noPackageIn}
}

// otherHarness is why a body's harness, other than the one p gives, is refused,
// with the way to an agent on it. A package's needs belong to its tool.
func (a *API) otherHarness(p packages.Package, filled packages.Filled, asked string) string {
	why := "harness: package " + p.Package + " runs on " + filled.Fields.Harness + ", and the body cannot change it. "
	if filled.Fields.Harness == "" {
		why = "harness: package " + p.Package + " takes its tool from an input, and the body cannot give it. "
	}
	if in := p.InputOf("harness"); in != "" {
		if of := p.Inputs.Properties[in]; of.Enum == nil || slices.Contains(of.Enum, asked) {
			return why + "Send its input with." + in + " in place of harness"
		}
	}
	for _, other := range a.cfg.Packages.List(packages.KindAgent) {
		if asked != "" && other.Spec["harness"] == asked {
			return why + "Use a package of that tool, such as " + other.Package
		}
	}
	return why + "Use that tool's own package; GET /api/v0/packages?kind=agent lists them"
}

// createAgent saves f as a new agent, made from the package from, and writes
// the reply. The door decided createAgent on every
// agent; the caller's policy decides it here on the agent's name. lines are its
// key's own; with none, the key keeps every line of its maker.
func (a *API) createAgent(w http.ResponseWriter, r *http.Request, f agents.Fields, from *event.PackageRef, lines policy.Spec) {
	if !callerOf(r).decide(a, w, "createAgent", policy.Named(policy.Agent, strings.TrimSpace(f.Name))) {
		return
	}
	why := boxSaid(f.Box)
	var decide func([]policy.Link) string
	if f.Box == nil {
		in, err := a.madeInBox(callerOf(r))
		if err != nil {
			a.internal(w)
			return
		}
		if in {
			why = []string{"box: this agent has the box, as the turn that made it runs in the box. " + boxGoes}
		} else {
			// Decided as it is saved, by the key it gets.
			decide = func(chain []policy.Link) (box string) {
				box, why = newBox(chain)
				return box
			}
		}
	}
	ag, err := a.agentsAs(r).CreateFrom(f, from, lines, decide)
	var gap *policy.Gap
	if errors.As(err, &gap) {
		a.refuse(w, callerOf(r), policy.Ask{Action: "createAgent", On: policy.Named(policy.Agent, strings.TrimSpace(f.Name))}, policy.Decision{Rule: gap.Error()})
		return
	}
	if a.agentFailed(w, r, err) {
		return
	}
	out := a.saved(callerOf(r), ag, a.onRunners(), map[string]error{})
	out.Policy = &lines
	out.Warnings = append(append(lines.Warnings(a.existsFor(callerOf(r))), why...), a.boxWarnings(ag)...)
	writeJSON(w, http.StatusCreated, out)
}

// boxGoes is what every reply that leaves an agent with the box says of it.
const boxGoes = "The box goes in 0.7.9: from then on the agent runs without it"

// boxSaid warns of a box a request named that is not none, nil for one it left out.
func boxSaid(box *string) []string {
	if box == nil || *box == policy.BoxNone {
		return nil
	}
	return []string{"box: " + boxGoes}
}

// madeInBox says a turn in the box asks. An agent it makes has the box too, or the
// turn would leave its box by making one.
func (a *API) madeInBox(c *caller) (bool, error) {
	if c.Turn == "" || a.cfg.Queue == nil {
		return false, nil
	}
	j, err := a.cfg.Queue.JobByTurn(queue.DefaultTeam, c.Turn)
	if errors.Is(err, queue.ErrNotFound) {
		return true, nil
	}
	return err == nil && !queue.NoBox(j.Kind, j.Spec), err
}

// newBox is the box of a new agent whose body says nothing of one, by its new key's
// chain, with why for the reply when it has the box: under a key that does not allow
// running without it, each turn would only end failed (queue/box.go).
func newBox(chain []policy.Link) (box string, why []string) {
	if d := policy.Decide(chain, policy.BoxAsk()); !d.Allow {
		return "", []string{"box: this agent has the box, as its key does not allow running without it: " + d.Line() + ". " + boxGoes}
	}
	return policy.BoxNone, nil
}

// boxWarnings says, for the reply to a write of ag, why its box: none does not
// give it a turn with no box. It decides nothing: the queue does, as each turn
// starts (queue/box.go).
func (a *API) boxWarnings(ag agents.Agent) []string {
	switch {
	case ag.Box == "":
		return nil
	case a.cfg.Keys == nil:
		return nil
	}
	chain, err := a.cfg.Keys.Chain(queue.DefaultTeam, ag.KeyID)
	if err != nil {
		return nil // its key ended: every turn is refused, and says so
	}
	if d := policy.Decide(chain, policy.BoxAsk()); !d.Allow {
		return []string{"box: its key does not allow Box::none, so its turns with no box will end failed: " + d.Rule + ". " + policy.BoxCure(d.Line())}
	}
	return nil
}

// turnsStopped says, for the reply to a change of key id's policy, which agents run
// without the box, or do when their asker does, and may not under the policy it has now: their next turns end
// failed (queue/box.go). It names those c may read, and counts the rest.
func (a *API) turnsStopped(c *caller, id string) []string {
	if a.cfg.Agents == nil {
		return nil
	}
	var names []string
	unread, line := 0, ""
	for _, ag := range a.cfg.Agents.List() {
		if ag.Box == "" {
			continue
		}
		chain, err := a.cfg.Keys.Chain(queue.DefaultTeam, ag.KeyID)
		if err != nil {
			continue // its key ended: it takes no turn
		}
		d := policy.Decide(chain, policy.BoxAsk())
		if d.Allow || d.Key != id {
			continue
		}
		line = d.Line()
		if c.keeps("listAgents", agentNamed(ag)) {
			names = append(names, ag.Name)
		} else {
			unread++
		}
	}
	const most = 5
	who := strings.Join(names[:min(len(names), most)], ", ")
	switch more := len(names) - min(len(names), most) + unread; {
	case line == "":
		return nil
	case who == "" && more == 1:
		who = "1 agent"
	case who == "":
		who = strconv.Itoa(more) + " agents"
	case more > 0:
		who += " and " + strconv.Itoa(more) + " more"
	}
	return []string{"box: the turns of " + who + " with no box will end failed under this key: " + line + ". " + policy.BoxCure(line)}
}

// newAgentKeys are the JSON names of NewAgent's fields.
var newAgentKeys = map[string]bool{"name": true, "description": true, "harness": true, "access": true, "model": true,
	"key_env": true, "mode": true, "box": true, "home": true, "memory": true, "from": true, "with": true, "policy": true, "file": true}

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
	if given("box") {
		out.Box = body.Box
	}
	if given("home") {
		out.Home = body.Home
	}
	if given("memory") {
		out.Memory = body.Memory
	}
	return out
}

func (a *API) updateSaved(w http.ResponseWriter, r *http.Request, id string) {
	if a.cfg.Agents == nil {
		writeError(w, http.StatusNotFound, noAgents)
		return
	}
	data, err := io.ReadAll(r.Body)
	var f AgentRequest
	if err != nil || !decodeObjectBytes(data, &f) {
		writeError(w, http.StatusBadRequest, badAgent)
		return
	}
	// The door decided updateAgent on the name it has. A new name is decided
	// too: lines name agents by name, so taking one is taking what they say
	// of it.
	old, gerr := a.cfg.Agents.Get(ids.AgentID(id))
	name := strings.TrimSpace(f.Name)
	renamed := gerr == nil && name != "" && name != old.Name
	if renamed {
		if strings.Contains(name, "*") {
			writeError(w, http.StatusBadRequest, agents.NoPattern)
			return
		}
		if !callerOf(r).decide(a, w, "updateAgent", policy.Named(policy.Agent, name)) {
			return
		}
	}
	ag, err := a.agentsAs(r).Update(ids.AgentID(id), agents.Fields(f))
	if a.notAbove(w, r, policy.Ask{Action: "updateAgent", On: policy.Named(policy.Agent, old.Name)}, err) || a.agentFailed(w, r, err) {
		return
	}
	out := a.saved(callerOf(r), ag, a.onRunners(), map[string]error{})
	if renamed {
		out.Warnings = a.linesNaming(callerOf(r), old.Name)
	}
	out.Warnings = append(append(out.Warnings, boxSaid(f.Box)...), a.boxWarnings(ag)...)
	writeJSON(w, http.StatusOK, out)
}

// linesNaming says, for the reply to a rename, which lines name an agent by
// the name it had: they match nothing now. Only of keys c may read.
func (a *API) linesNaming(c *caller, name string) []string {
	if a.cfg.Keys == nil {
		return nil
	}
	keys, err := a.cfg.Keys.Keys(queue.DefaultTeam)
	if err != nil {
		return nil
	}
	var out []string
	for _, k := range keys {
		if k.Policy == nil || !c.readsKey(k) {
			continue
		}
		for _, line := range k.Policy.Naming(policy.Agent, name) {
			out = append(out, k.ID+" "+line+" names the agent by its old name; it matches nothing now")
		}
	}
	return out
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
	old, _ := a.cfg.Agents.Get(ids.AgentID(id))
	err := a.agentsAs(r).Remove(ids.AgentID(id))
	if a.notAbove(w, r, policy.Ask{Action: "removeAgent", On: policy.Named(policy.Agent, old.Name)}, err) || a.agentFailed(w, r, err) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// agentsAs is the saved agents, written by r's caller: a new agent's key is
// made by its key, or, for a turn, by its agent's.
func (a *API) agentsAs(r *http.Request) agents.Editor {
	return a.cfg.Agents.As(askedBy(r), actorOf(r))
}

// agentFailed answers err, if there is one, and says whether it did.
func (a *API) agentFailed(w http.ResponseWriter, r *http.Request, err error) bool {
	var bad *agents.Invalid
	switch {
	case err == nil:
		return false
	case a.writeKeyEnded(w, r, err):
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
