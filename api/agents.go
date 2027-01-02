package api

// /api/v0/agents: the saved agents. An agent is a harness, how it reaches its
// model, the model and a name; a turn names one by id.

import (
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/needs"
	"github.com/staysup/agentbus/packages"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
)

// AgentList is the answer to GET /api/v0/agents.
type AgentList struct {
	Agents []SavedAgent `json:"agents"`
}

// SavedAgent is one saved agent, as the API sends it (agents.Agent). Whether
// its key is set is answered by GET /api/v0/subscriptions (api_keys for a
// stored key, env_keys for an openrouter agent's key_env), not carried here.
type SavedAgent struct {
	Viewed      viewed             `json:"-"`
	ID          ids.AgentID        `json:"id" doc:"The agent's id. A session's first turn names it in agent, and the session's turns all run on it."`
	Name        string             `json:"name" doc:"What the person calls it, such as Claude Code · sonnet. Unique, ignoring case."`
	Description string             `json:"description,omitempty" doc:"The agent's role: a first line that says what it is for, then, after a blank line, the role text, at most 16 KiB. A turn is told it whole, after the rules of the keys above the agent's own. A claude or codex turn gets both in its instructions, or for codex at the head of its message, when its own config sets developer_instructions or the text is too long. Where the tool resumes the conversation itself (no own replay), each turn is given them again in the same way, and the tool resumes only while what the conversation began with, these, the turn's own facts and the folder's AGENTS.md where AgentBus gives it, is what a turn is given now; after a change the turn starts a new conversation, with the earlier turns as text. A conversation begun in a terminal goes on and is told them at the head of each message. An opencode or agy turn gets both at the head of its message. Under no rules, a turn told in its message goes without its role when that message starts with / and the tool runs such a line as its own command (agy, claude), or, for agy, leaves no room: its turn.started says so in unkept. Absent when none was given."`
	Owner       event.Owner        `json:"owner" doc:"Whose authority and subscription the agent uses: today the person who owns this record (kind person, and the id events carry in for)."`
	Harness     string             `json:"harness" doc:"The program that runs the agent's loop."`
	Access      string             `json:"access" doc:"How the harness reaches its model: subscription (the tool's own login on the machine that runs the turn), openrouter (the OpenRouter key, the secret model/openrouter), api (the vendor's API key, the secret model/<name>), or a provider: xai (the xAI API key, the secret model/xai). Each key is set with PUT /api/v0/secrets/model/<name>."`
	Model       string             `json:"model,omitempty" doc:"The model, passed as --model. Absent: the harness's own default."`
	KeyEnv      string             `json:"key_env,omitempty" doc:"For openrouter: the name of the variable the agent's CLI reads its key from. It holds only a placeholder: control's relay adds the key, the secret model/openrouter. Control reads no key from its environment. Never the key."`
	KeyID       string             `json:"key_id" doc:"The id of the agent's own key, made with it: its turns act with it. It has no value, and GET /api/v0/keys lists it. Revoking it, or a key above it, ends the agent's work: it takes no new turn. Removing the agent ends it, and every key and agent made below it."`
	Policy      *policy.Spec       `json:"policy,omitempty" doc:"On the reply to a create: the lines its key holds, sent or its package's. GET /api/v0/keys/{key_id} reads them later."`
	From        *event.PackageRef  `json:"from,omitempty" doc:"The package the agent was made from: its name, its version and what that version needs of a machine, kept as made and read-only, with source file when the package's text came with the create. Absent for an agent made without one, as releases before 0.7.8 made some. The agent's own fields say how its turns run, and from.needs where they may."`
	Mode        string             `json:"mode" doc:"Where the agent's edits land: direct (where it is pointed, the folder as it is too), or copy, which only an agent saved before 0.7.7 has. Set when the agent is created, and fixed after. In a session with no folder it changes nothing. What it may do is its key's lines' to say (key_id). A copy agent is refused on a folder with 409. Whoever opens a session never picks it."`
	Home        string             `json:"home" doc:"Whose setup the agent's harness reads: person (the person's own config folder, as before) or agent (a config folder of the agent's own on each machine that runs it, kept across its sessions). An agent with home agent made from 0.7.8 on has login, which says the login its turns use, and a home that holds nothing of yours: only its own files and no home_files. Claude Code there loads no MCP server but AgentBus's tools, none of a folder's .mcp.json; Codex and agy still load what the folder's own files name. Add an integration for a server it needs. The folder's own CLAUDE.md, AGENTS.md and .claude files still load. One saved before 0.7.8 has no login: on access subscription its turns run on a login of the home's own or end failed with the line that logs it in, and never use your own. An edit may change it either way (PUT /api/v0/agents/{id}); the agent's own home stays on each machine, and is used again when it goes back."`
	Login       string             `json:"login,omitempty" doc:"For an agent whose home is its own, made from 0.7.8 on: which login its turns use, read-only. machine: the tool's own login on the machine that runs the turn, the one its user logged in there, with the tool's settings in the agent's home (Claude Code). If the tool is not logged in there, the turn ends failed, naming the tool and the machine. home: a login kept in the agent's home on each machine, which you log in there (Codex and agy; GET /api/v0/runners lists each home's line under logins). none: a key, with no login of the tool's; the turn never uses one of the machine's. Set from harness and access when the agent is made, and again when an edit changes either or moves its home to agent. Absent: home person, or an agent saved before 0.7.8, whose turns run as they always did; that one gets a login only when it is moved to person and back."`
	Needs       []needs.RunnerNeed `json:"needs,omitempty" doc:"What a machine must have to run the agent's turns, beside from.needs, as whoever made or edited the agent said: each a thing by name, with a version range or not, or an operating system, with how a person gets it. Its turns run only on a machine that has all of from.needs and all of these, by the one rule from.needs is read by. Absent: none of its own."`
	Files       []AgentFile        `json:"files,omitempty" doc:"The agent's files, by path: each written into its home on each machine, below the tool's config folder, at each turn's start, read-only. GET /api/v0/agents/{id}/files/{path} reads one, and PUT and DELETE there change it. A file changed in the home is moved to memory-kept there and this one written in its place. Only an agent with login is given one. One moved to home person keeps its files, unused: they are in no home of yours, none can be written, one can be removed, and they are written in its own home again when it goes back. Absent: none, and in GET /api/v0/agents, which leaves them out."`
	Ready       bool               `json:"ready" doc:"Its key, and every key above it, still works, and one machine seen in the last minute has all of from.needs and needs, and the agent's own harness; a harness that is not its own is not counted. For an agent with neither, whose turns are held to none: some machine has each name its package in this release needs. True for an agent made from no package, or from one that needs nothing. It does not say whether the harness is signed in: GET /api/v0/harnesses does."`
	Why         string             `json:"why,omitempty" doc:"When not ready: why, in the words a turn on it is refused with when its key has ended, else the need that is not met, with how to meet it, in the package's own words."`
	NeedsNote   string             `json:"needs_note,omitempty" doc:"For an agent made from an older version of its package, when the package now needs a system or a version of something and the agent is not held to it: what it needs now, and how to be held to it. One sentence or two of at most 300 bytes for a person. Absent otherwise."`
	CannotRunOn []MachineRefusal   `json:"cannot_run_on,omitempty" doc:"Each machine that lacks something of from.needs or needs, with why: a turn or a new session of the agent there is refused with 409. A machine that has not said yet what it has is not in it: a turn there waits. Absent when there is none, for an agent with neither, and when your key may not list the machines (listRunners)."`
	Created     time.Time          `json:"created"`
	Updated     time.Time          `json:"updated"`
	Version     string             `json:"version" doc:"The agent's version: a count of this agent's own changes. It moves up by one with each and never repeats. GET /api/v0/agents/{id} sends it as ETag too. Send it quoted in If-Match, such as If-Match: \"17\", to edit or remove the agent from what you read."`
	Warnings    []string           `json:"warnings,omitempty" doc:"On the reply to a create: what in its key's policy matches nothing now. On the reply to a rename: the policy lines that name the agent by its old name, and so match nothing now. On the reply to an edit that changes home: for each connected machine you may list that has the tool, the login a turn of the agent on access subscription would lack there now, in the words that turn ends with."`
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
	badNewAgent = "the body must be one JSON object with from, a package's name, or file, a package's text, and optionally with, the package's inputs, and name, description, access, model, key_env, mode, home, needs and policy"
	noPackageIn = `name the package to make the agent from, such as {"from": {"package": "claude"}}; GET /api/v0/packages?kind=agent lists them. For a package of your own, send its text in file`
	twoPackages = "send from, a package's name, or file, a package's text, not both"
	badAgent    = "the body must be one JSON object with name, harness and access, and optionally model, key_env, description, mode, home and needs"
	tooManyAgs  = "too many agents; remove some first"
)

// filesApart is why an agent's body that names its files is refused. memory is
// what they were called up to 0.8.2, where a body held their text.
const filesApart = "an agent's files are written one at a time: PUT each one's bytes to /api/v0/agents/{id}/files/{path}"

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
	return SavedAgent{Viewed: viewOf(ag.ID), Ready: why == "", Why: why, NeedsNote: note, CannotRunOn: cannotRunOn(c, ag, found), ID: ag.ID, Name: ag.Name, Description: ag.Description, Owner: ag.Owner, Harness: ag.Harness, Access: ag.Access, Model: ag.Model,
		KeyEnv: ag.KeyEnv, KeyID: ag.KeyID, From: ag.From, Needs: ag.Needs, Mode: ag.Mode, Home: ag.Home, Login: ag.Login, Files: agentFilesOf(ag), Created: ag.Created, Updated: ag.Updated, Version: string(ag.Tag())}
}

// agentVersionDoc says how an agent's write names the version it read.
const agentVersionDoc = "Name the version you read in If-Match: the agent's ETag, or the version field of GET /api/v0/agents, quoted; * replaces whatever is there. " +
	"A version the agent is no longer at gets 412, and nothing changes: another write came in between. " +
	"A write without If-Match is accepted in this release, as *, and will be refused with 428 in a later one. "

// agentWriteHeaders are the request headers an agent's write reads.
var agentWriteHeaders = []param{{name: "If-Match", doc: "The agent's version, quoted, as ETag sends it, or * to replace whatever is there. " +
	"Optional in this release; a later release refuses a write without it with 428."}}

var (
	agentChanged = fail(http.StatusPreconditionFailed, "The agent changed since the version in If-Match was read. GET it again and apply your change to what is there now.")
	agentNoMatch = fail(http.StatusPreconditionRequired, "If-Match is not one quoted version or *.")
)

// agentIfMatchRequired refuses an agent's write that sends no If-Match with
// 428, as a secret's write is. Off in this release, so a cockpit that sends
// none keeps working; set it true to refuse, and change the routes' docs.
const agentIfMatchRequired = false

// agentChangedMsg is the 412 of a write whose If-Match is not the agent's
// version.
const agentChangedMsg = "the agent changed since the version in If-Match was read; GET it again and apply your change to what is there now"

// agentMatch is the version an agent's write names in If-Match, or false
// once it has answered. While agentIfMatchRequired is off, a write with no
// If-Match is taken as If-Match: *. One that is there and names no version, an
// empty one too, never is.
func agentMatch(w http.ResponseWriter, r *http.Request) (agentrow.Version, bool) {
	sent := r.Header.Values("If-Match")
	if len(sent) == 0 && !agentIfMatchRequired {
		return agentrow.Any, true
	}
	if len(sent) == 1 {
		if v, ok := ifMatch(sent[0]); ok {
			return v, true
		}
	}
	writeError(w, http.StatusPreconditionRequired, "send If-Match with the ETag of your GET, or * to replace whatever is there")
	return agentrow.Any, false
}

// ifMatch is the version an If-Match of m names, and false when it names none.
// The version is an HTTP entity tag (RFC 9110, 8.8.3): the bytes between
// two double quotes, compared as written. Nothing in it is unescaped, so
// "\x31" is not "1", and a tag in other quotes ('1', `1`) names none.
func ifMatch(m string) (agentrow.Version, bool) {
	m = strings.TrimSpace(m)
	if m == "*" {
		return agentrow.Any, true
	}
	if len(m) < 3 || m[0] != '"' || m[len(m)-1] != '"' {
		return agentrow.Any, false
	}
	v := m[1 : len(m)-1]
	for i := 0; i < len(v); i++ {
		// etagc: %x21 / %x23-7E / obs-text
		if c := v[i]; c < 0x21 || c == '"' || c == 0x7f {
			return agentrow.Any, false
		}
	}
	if v == "*" {
		return agentrow.Any, false
	}
	return agentrow.Version(v), true
}

// setAgentVersion sends ag's version as the ETag.
func setAgentVersion(w http.ResponseWriter, ag agents.Agent) {
	w.Header().Set("ETag", strconv.Quote(string(ag.Tag())))
	// A page on another origin reads it only when it is exposed.
	w.Header().Set("Access-Control-Expose-Headers", "ETag")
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
	out, found, known := make([]SavedAgent, 0, len(list)), a.onRunners(callerOf(r)), map[string]error{}
	c := callerOf(r)
	for _, ag := range list {
		// One the caller's policy may not read is left out.
		if c.keeps("listAgents", c.agent(ag.ID)) {
			one := a.saved(c, ag, found, known)
			one.Files = nil // up to 2,000 for each agent: its own read names them
			out = append(out, one)
		}
	}
	a.writeShown(w, c, http.StatusOK, &AgentList{out}, "listAgents")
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
	out := a.saved(callerOf(r), ag, a.onRunners(callerOf(r)), map[string]error{})
	setAgentVersion(w, ag)
	a.writeShown(w, callerOf(r), http.StatusOK, &out, "getAgent")
}

func (a *API) createSaved(w http.ResponseWriter, r *http.Request) {
	if a.cfg.Agents == nil {
		writeError(w, http.StatusNotFound, noAgents)
		return
	}
	data, err := io.ReadAll(r.Body)
	var f newAgentBody
	var sent map[string]json.RawMessage
	if err != nil || json.Unmarshal(data, &sent) != nil {
		writeError(w, http.StatusBadRequest, badNewAgent)
		return
	}
	// Only the fields' own names: Go's decoder also takes "Name" for name,
	// which the override below would not see. Before the decode, so a field it
	// does not know is named.
	for k := range sent {
		if k == "memory" || k == "files" {
			writeError(w, http.StatusBadRequest, k+": "+filesApart)
			return
		}
		if !newAgentKeys[k] {
			writeError(w, http.StatusBadRequest, k+": is not a field of a new agent; the names are lowercase, such as name and key_env")
			return
		}
	}
	if !decodeObjectBytes(data, &f) {
		writeError(w, http.StatusBadRequest, badNewAgent)
		return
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
	a.createAgent(w, r, fields, filled.Texts, p.Ref(), lines)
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
// agent; the caller's policy decides it here on the agent's name. texts are its
// package's files, whose bytes are kept before the agent names them. lines are its
// key's own; with none, the key keeps every line of its maker.
func (a *API) createAgent(w http.ResponseWriter, r *http.Request, f agents.Fields, texts map[string]string, from *event.PackageRef, lines policy.Spec) {
	if !callerOf(r).decide(a, w, "createAgent", callerOf(r).making(policy.Agent, strings.TrimSpace(f.Name))) {
		return
	}
	failed := func(err error) bool {
		var gap *policy.Gap
		if errors.As(err, &gap) {
			a.refuse(w, callerOf(r), question{do: "createAgent", of: callerOf(r).making(policy.Agent, strings.TrimSpace(f.Name))}, policy.Decision{Rule: gap.Error()})
			return true
		}
		return a.agentFailed(w, r, err)
	}
	// All that can be known is asked before a byte is kept: what the agent may be, then
	// whether the caller's key may make it with these lines. The create asks it again.
	// What can still refuse it then is another write in between, or a database that
	// fails. The bytes stay in the store in that case, and that is accepted.
	if len(f.Files) > 0 {
		err := a.cfg.Agents.CheckNew(f)
		if err == nil && a.cfg.Queue != nil {
			err = a.cfg.Queue.MayAddAgent(askedBy(r), lines)
		}
		if failed(err) {
			return
		}
	}
	for p, f := range f.Files {
		if !a.keepFile(w, r.Context(), f, []byte(texts[p])) {
			return
		}
	}
	ag, err := a.agentsAs(r).CreateFrom(f, from, lines)
	if failed(err) {
		return
	}
	out := a.saved(callerOf(r), ag, a.onRunners(callerOf(r)), map[string]error{})
	out.Policy = &lines
	out.Warnings = a.warningsOf(callerOf(r), ag.KeyID, lines)
	setAgentVersion(w, ag)
	a.writeShown(w, callerOf(r), http.StatusCreated, &out, "createAgent")
}

// newAgentKeys are the JSON names of NewAgent's fields.
var newAgentKeys = map[string]bool{"name": true, "description": true, "harness": true, "access": true, "model": true,
	"key_env": true, "mode": true, "home": true, "needs": true, "from": true, "with": true, "policy": true, "file": true}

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
	if given("needs") {
		out.Needs = body.Needs
	}
	return out
}

// badAgentBody is why an update's body is refused: the first field, by name, an
// agent does not have, or what the body must be.
func badAgentBody(data []byte) string {
	var sent map[string]json.RawMessage
	if json.Unmarshal(data, &sent) != nil {
		return badAgent
	}
	for _, k := range slices.Sorted(maps.Keys(sent)) {
		if k == "memory" || k == "files" {
			return k + ": " + filesApart
		}
		var f AgentRequest
		if one, err := json.Marshal(map[string]any{k: nil}); err == nil && !decodeObjectBytes(one, &f) {
			return k + ": is not a field of an agent"
		}
	}
	return badAgent
}

func (a *API) updateSaved(w http.ResponseWriter, r *http.Request, id string) {
	if a.cfg.Agents == nil {
		writeError(w, http.StatusNotFound, noAgents)
		return
	}
	match, ok := agentMatch(w, r)
	if !ok {
		return
	}
	data, err := io.ReadAll(r.Body)
	var f AgentRequest
	if err != nil || !decodeObjectBytes(data, &f) {
		writeError(w, http.StatusBadRequest, badAgentBody(data))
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
		if !callerOf(r).decide(a, w, "updateAgent", callerOf(r).making(policy.Agent, name)) {
			return
		}
	}
	// A move to the person's home gives the agent what a create of one there
	// gives: the person's own config and login of its tool on each machine. So
	// it is decided as that create is, on the name it will have, and a caller
	// whose policy may not make such an agent may not move one there either.
	if gerr == nil && movesToPerson(old, &f) {
		if !callerOf(r).decide(a, w, "createAgent", callerOf(r).making(policy.Agent, cmp.Or(name, old.Name))) {
			return
		}
	}
	of := callerOf(r).agent(ids.AgentID(id)) // by the name it had
	was, ag, err := a.agentsAs(r).UpdateIf(ids.AgentID(id), agents.Fields(f), match)
	if a.notAbove(w, r, question{do: "updateAgent", of: of}, err) || a.agentFailed(w, r, err) {
		return
	}
	found := a.onRunners(callerOf(r))
	out := a.saved(callerOf(r), ag, found, map[string]error{})
	// What this edit changed is read from the agent it replaced, not from old:
	// another edit may have come between.
	if ag.Name != was.Name {
		out.Warnings = a.linesNaming(callerOf(r), was.Name)
	}
	if ag.Home != was.Home {
		out.Warnings = append(out.Warnings, a.loginsMissing(callerOf(r), ag, found)...)
	}
	setAgentVersion(w, ag)
	a.writeShown(w, callerOf(r), http.StatusOK, &out, "updateAgent")
}

// movesToPerson says f moves old, the agent as it was read, to the person's home.
// For an agent read there already, f says nothing of its home from here on: should
// another edit move it away before this one is written, it stays away, as if this
// one had come first. Else this one would move it there with nobody asked.
func movesToPerson(old agents.Agent, f *AgentRequest) bool {
	if f.Home != agents.HomePerson {
		return false
	}
	if old.Home == agents.HomePerson {
		f.Home = ""
		return false
	}
	return true
}

// loginsMissing says, for each connected machine c may name that has ag's tool,
// what login a turn of ag on its tool's own login would lack there now, in the
// words that turn ends with: the machine's own login of the tool for home person
// or login machine (jobs.LoginOn), and for a home with a login of its own, the
// home's, signed out or never signed in. One that a turn found ended is named as not
// logged in, as it is listed. A home not reported yet reads as not
// signed in: the runner makes it and reports its line within seconds. None on a
// key, and none where the caller may not list the machines. found is the reply's
// own read of the machines, so the edit reads them once.
func (a *API) loginsMissing(c *caller, ag agents.Agent, found func() (machinesNow, error)) []string {
	h, ok := harness.Get(ag.Harness)
	if !ok || !harness.Offers(h.Info(), ag.Access) || ag.Access != harness.Subscription || !listsMachines(c) {
		return nil
	}
	on, err := found()
	if err != nil {
		return nil
	}
	sp := AgentSpec(ag)
	var out []string
	for _, rn := range on.near {
		if !on.names(rn.MachineID()) || rn.ReadCLI(ag.Harness, on.now).Reason == queue.ReasonNotInstalled {
			continue
		}
		home, why := jobs.LoginOn(rn, sp, on.now)
		if why == "" && home {
			if row, _ := rn.HomeLogin(ag.ID, ag.Harness, on.now); !row.Own {
				why = run.NotSignedInHome(h.Info(), rn.Name)
			}
		}
		if why != "" {
			out = append(out, why)
		}
	}
	return out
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
	match, ok := agentMatch(w, r)
	if !ok {
		return
	}
	// Its key ends with it. The key.revoked in the record then has each machine
	// remove the agent's own home (jobs/lifecycle.go).
	of := callerOf(r).agent(ids.AgentID(id))
	err := a.agentsAs(r).RemoveIf(ids.AgentID(id), match)
	if a.notAbove(w, r, question{do: "removeAgent", of: of}, err) || a.agentFailed(w, r, err) {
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
	case errors.Is(err, agentrow.ErrChanged):
		writeError(w, http.StatusPreconditionFailed, agentChangedMsg)
	case errors.Is(err, agents.ErrFull):
		writeError(w, http.StatusConflict, tooManyAgs)
	default:
		a.internal(w)
	}
	return true
}
