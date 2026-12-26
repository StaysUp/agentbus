package api

// POST /api/v0/programs: a program (packages/program.go) planned, by dry_run:
// what adding it would make, in words and as data. It stores no program. Adding
// one is not built yet.
//
// The plan tells its reader nothing its key may not read. An agent or an
// integration the key may not read is named as the file names it, and no more:
// whether it exists is said nowhere in the answer, in the same words either way.

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/staysup/agentbus/packages"
	"github.com/staysup/agentbus/policy"
)

// ProgramRequest is the body of POST /api/v0/programs.
type ProgramRequest struct {
	File   string                     `json:"file,omitempty" doc:"The program's file, as text in YAML or JSON: a package of kind program, at most 64 KiB. Send file or from."`
	From   *ProgramFrom               `json:"from,omitempty" doc:"In place of file: a program package control serves (GET /api/v0/packages?kind=program)."`
	With   map[string]json.RawMessage `json:"with,omitempty" doc:"The program's inputs by name, each a string."`
	Name   string                     `json:"name,omitempty" doc:"The name it is added under: a lowercase letter, then up to 63 lowercase letters, digits and underscores. Absent: the package's name."`
	DryRun bool                       `json:"dry_run,omitempty" doc:"True: answer the plan, and make nothing. Required in this release, which adds no program yet."`
}

// ProgramFrom names the package a program is planned from.
type ProgramFrom struct {
	Package string `json:"package" doc:"The name of a program package, as GET /api/v0/packages?kind=program lists it."`
}

// ProgramChecked is the answer to a dry run.
type ProgramChecked struct {
	Valid bool         `json:"valid" doc:"The file and its inputs pass the check."`
	Field string       `json:"field,omitempty" doc:"When not valid: the field the refusal is about, such as spec.triggers.monday.timezone or with.repo. Absent for the file as a whole."`
	Error string       `json:"error,omitempty" doc:"When not valid: why, and how to fix it. One refusal, the first found."`
	Plan  *ProgramPlan `json:"plan,omitempty" doc:"When valid: what adding it would make."`
}

// ProgramPlan is what adding a program would make.
type ProgramPlan struct {
	Name         string               `json:"name" doc:"The name it would be added under."`
	Package      string               `json:"package" doc:"Its package."`
	Version      int                  `json:"version" doc:"Its package's version."`
	Title        string               `json:"title" doc:"What a person calls it."`
	Words        []string             `json:"words" doc:"The plan for a person to read, one line for each thing below."`
	Agents       []PlannedAgent       `json:"agents" doc:"The agents its file names, in needs.agents and in filters."`
	Integrations []PlannedIntegration `json:"integrations" doc:"The integrations it expects (uses). Nothing is added or granted by them."`
	Key          *PlannedKey          `json:"key,omitempty" doc:"The one key its timer and event triggers would ask with. Absent for a program with call triggers only: a call is asked with its caller's key."`
	Triggers     []PlannedTrigger     `json:"triggers" doc:"Its timer and event triggers, by name: an on each."`
	Tools        []PlannedTool        `json:"tools" doc:"Its call triggers, by name: a tool each."`
	Needs        []PlannedNeed        `json:"needs" doc:"What it needs and does not have now, each with how to meet it. None stops an add. What your key may not read is not listed here."`
}

// PlannedAgent is an agent a program names.
type PlannedAgent struct {
	Name   string `json:"name" doc:"Its name, as the file has it."`
	Exists *bool  `json:"exists,omitempty" doc:"Whether a saved agent has exactly this name. Absent when your key may not read an agent of this name, whether there is one or not."`
}

// PlannedIntegration is an integration a program expects.
type PlannedIntegration struct {
	Name  string `json:"name" doc:"Its name."`
	Ready *bool  `json:"ready,omitempty" doc:"Whether it is added and ready to use. Absent when your key may not read it."`
}

// PlannedKey is the key a program would get.
type PlannedKey struct {
	Policy policy.Spec `json:"policy" doc:"Its lines: startTurn on each agent its timer and event triggers start, and nothing else. Adding it would need a key that holds them; the plan does not say whether yours does."`
}

// PlannedTrigger is a timer or event trigger, its inputs filled in.
type PlannedTrigger struct {
	Name       string           `json:"name" doc:"Its name."`
	When       string           `json:"when" doc:"What starts it, in words, such as every Monday at 09:00, Europe/Belgrade."`
	Every      string           `json:"every,omitempty" doc:"A timer's interval, such as 30m."`
	Cron       string           `json:"cron,omitempty" doc:"A timer's five cron fields."`
	Timezone   string           `json:"timezone,omitempty" doc:"The zone cron is read in."`
	Event      string           `json:"event,omitempty" doc:"The event it waits for: turn.completed."`
	Filter     *packages.Filter `json:"filter,omitempty" doc:"Which events it fires on: every field given must match."`
	OneSession bool             `json:"one_session,omitempty" doc:"Every firing goes on in one session."`
	ReplyTo    string           `json:"reply_to,omitempty" doc:"The session each reply is delivered to. The plan does not check that it exists."`
	Turn       map[string]any   `json:"turn" doc:"The turn each firing starts: fields of POST /api/v0/turns."`
}

// PlannedTool is a call trigger, its inputs filled in.
type PlannedTool struct {
	Name        string         `json:"name" doc:"The tool's name, the trigger's. The plan does not check whether a tool has it already."`
	Description string         `json:"description" doc:"What it does, as a model reads it."`
	Inputs      map[string]any `json:"inputs" doc:"Its arguments, as one JSON Schema object."`
	Turn        map[string]any `json:"turn" doc:"The turn each call starts, asked with the caller's key: fields of POST /api/v0/turns, where $call.<name> takes the call's argument."`
}

// PlannedNeed is one thing a program needs and does not have.
type PlannedNeed struct {
	Kind string `json:"kind" doc:"agent or integration."`
	Name string `json:"name" doc:"Its name."`
	How  string `json:"how" doc:"How to meet it."`
}

const (
	badProgramBody = "the body must be one JSON object with dry_run, and file (the program's file, as text) or from ({\"package\": \"<name>\"}), and optionally with and name"
	noProgramAdd   = "adding a program is not built yet: send dry_run true for its plan"
)

var programRoutes = []route{
	{method: "POST", path: "/api/v0/programs", op: "checkProgram", level: policy.Read, in: inNone,
		tag:     "Packages",
		summary: "Plan a program",
		doc: "Check a program and answer what adding it would make, with dry_run true. It stores no program and makes nothing the plan names. Adding one is not built yet: without dry_run it is 501.\n\n" +
			"A program is a package of kind program, sent as text in file, or named in from. It lists triggers. Each has exactly one thing that starts it: every (30m, 2h, 1d), cron with timezone, event (turn.completed) with a filter, or call, which makes a tool. Each has the turn it starts: agent, prompt, and optionally model, timeout_minutes, session, report and folder. It holds no steps and no conditions, and it makes no agent: needs.agents names those it starts.\n\n" +
			"A value may be $inputs.<name>, filled from with, or, in the turn of a call trigger, $call.<name>, filled at each call. Inside a prompt a reference stands in braces: {$inputs.repo}. An optional input with no value leaves its field out, and is empty text inside a prompt.\n\n" +
			"The plan says, in words and as data: each agent the file names and whether it exists, the lines its key would get, each timer and event trigger, each tool, and each unmet need with how to meet it. An unmet need stops nothing. What your key may not read, the plan says nothing of but the name in the file. " +
			"A file or an input that is refused answers 200 with valid false, the field and how to fix it.\n\n" +
			"Limits: a file of 64 KiB, " + strconv.Itoa(packages.MaxTriggers) + " triggers, " + strconv.Itoa(packages.MaxProgramAgents) + " agents in needs.agents, 256 KiB for a prompt with its inputs filled in and 2 MiB for all of a program's prompts together, an interval from 1m to 365d, and a body of 2 MiB.",
		body: ProgramRequest{},
		replies: []reply{ok(200, ProgramChecked{}, "Checked: the plan, or the field and why."), badRequest,
			fail(http.StatusRequestEntityTooLarge, "The body is over 2 MiB."), storeFailed,
			fail(http.StatusNotImplemented, "The body has no dry_run: adding a program is not built yet.")},
		serve: plain((*API).planProgram)},
}

func (a *API) planProgram(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(r.Body)
	var tooBig *http.MaxBytesError
	var body ProgramRequest
	switch {
	case errors.As(err, &tooBig):
		writeError(w, http.StatusRequestEntityTooLarge, "the body is at most 2 MiB")
		return
	case err != nil || !decodeObjectBytes(data, &body) || (body.File == "") == (body.From == nil):
		writeError(w, http.StatusBadRequest, badProgramBody)
		return
	}
	// As every call but a GET, it answers only a caller whose key is still live
	// once the call is in.
	if err := a.withLive(r, func() error { return nil }); writeRevoked(w, err) {
		return
	} else if err != nil {
		a.internal(w)
		return
	}
	if !body.DryRun {
		writeError(w, http.StatusNotImplemented, noProgramAdd)
		return
	}
	var p packages.Package
	if body.From != nil {
		var ok bool
		if p, ok = a.cfg.Packages.Get(packages.KindProgram, body.From.Package); !ok {
			writeError(w, http.StatusBadRequest, "from.package: no program package has this name; GET /api/v0/packages?kind=program lists them")
			return
		}
	} else if p, err = packages.Parse([]byte(body.File)); err != nil {
		var bad *packages.Refusal
		if !errors.As(err, &bad) {
			a.internal(w)
			return
		}
		writeJSON(w, http.StatusOK, ProgramChecked{Field: bad.Field, Error: bad.Error()})
		return
	}
	prog, bad := packages.FillProgram(p, body.With)
	if bad != nil {
		writeJSON(w, http.StatusOK, ProgramChecked{Field: bad.Field, Error: bad.Error()})
		return
	}
	name := body.Name
	if name == "" {
		name = p.Package
	}
	if !packages.NameShape.MatchString(name) {
		writeJSON(w, http.StatusOK, ProgramChecked{Field: "name", Error: "name: must be a lowercase letter, then up to 63 lowercase letters, digits and underscores"})
		return
	}
	plan, err := a.planOf(callerOf(r), name, p, prog)
	if err != nil {
		a.internal(w)
		return
	}
	writeJSON(w, http.StatusOK, ProgramChecked{Valid: true, Plan: plan})
}

// planOf is what adding prog, package p filled in, under name would make, as c
// may see it.
func (a *API) planOf(c *caller, name string, p packages.Package, prog packages.Program) (*ProgramPlan, error) {
	out := &ProgramPlan{Name: name, Package: p.Package, Version: p.Version, Title: p.Title, Agents: []PlannedAgent{},
		Integrations: []PlannedIntegration{}, Triggers: []PlannedTrigger{}, Tools: []PlannedTool{}, Needs: []PlannedNeed{}}
	var named, starts []string // the agents the file names, and those its key starts
	if p.Needs != nil {
		named = slices.Clone(p.Needs.Agents)
	}
	for _, t := range prog.Triggers {
		if t.Call != nil {
			out.Tools = append(out.Tools, PlannedTool{Name: t.Name, Description: t.Call.Description, Inputs: t.Call.Inputs, Turn: t.Turn})
			continue
		}
		out.Triggers = append(out.Triggers, PlannedTrigger{Name: t.Name, When: t.When(), Every: t.Every, Cron: t.Cron, Timezone: t.Timezone,
			Event: t.Event, Filter: t.Filter, OneSession: t.OneSession, ReplyTo: t.ReplyTo, Turn: t.Turn})
		if !slices.Contains(starts, t.Agent()) {
			starts = append(starts, t.Agent())
		}
		if t.Filter != nil && t.Filter.Agent != "" && !slices.Contains(named, t.Filter.Agent) {
			named = append(named, t.Filter.Agent)
		}
	}
	say := func(line string) { out.Words = append(out.Words, line) }
	need := func(kind, name, how string) {
		out.Needs = append(out.Needs, PlannedNeed{Kind: kind, Name: name, How: how})
	}

	found := a.onRunners()
	for _, n := range named {
		exists, how, err := a.plannedAgent(c, n, found)
		if err != nil {
			return nil, err
		}
		out.Agents = append(out.Agents, PlannedAgent{Name: n, Exists: exists})
		switch {
		case exists == nil:
			say("Agent " + n + ": your key may not read an agent of this name, so the plan does not say whether there is one.")
		case *exists:
			say("Agent " + n + ": exists.")
		default:
			say("Agent " + n + ": does not exist yet.")
		}
		if how != "" {
			need(packages.KindAgent, n, how)
		}
	}
	if len(starts) > 0 {
		slices.Sort(starts)
		key := &PlannedKey{}
		for _, n := range starts {
			key.Policy.Allow = append(key.Policy.Allow, policy.Rule{Action: "startTurn", On: policy.Named(policy.Agent, n)})
		}
		out.Key = key
		say("One key, which may start turns of " + strings.Join(starts, ", ") + " and nothing else.")
	}
	for _, t := range out.Triggers {
		say("Trigger " + t.Name + ", " + t.When + ": " + t.Turn["agent"].(string) + ".")
	}
	for _, t := range out.Tools {
		say("Tool " + t.Name + ": " + packages.FirstLine(t.Description))
	}
	for _, u := range p.Uses {
		n := strings.TrimPrefix(u, packages.KindIntegration+"/")
		if slices.ContainsFunc(out.Integrations, func(i PlannedIntegration) bool { return i.Name == n }) {
			continue
		}
		ready, how, err := a.plannedIntegration(c, n)
		if err != nil {
			return nil, err
		}
		out.Integrations = append(out.Integrations, PlannedIntegration{Name: n, Ready: ready})
		switch {
		case ready == nil:
			say("Integration " + n + ": your key may not read it, so the plan does not say whether it is ready.")
		case *ready:
			say("Integration " + n + ": ready.")
		default:
			say("Integration " + n + ": not ready.")
			need(packages.KindIntegration, n, how)
		}
	}
	for _, n := range out.Needs {
		say("Needed: " + n.Kind + " " + n.Name + ": " + n.How)
	}
	return out, nil
}

// plannedAgent says whether a saved agent is named exactly name, and what is
// still needed for its turns, with how. exists is nil when c may not read an
// agent of that name, and then nothing was looked up.
func (a *API) plannedAgent(c *caller, name string, found func() (map[string]bool, error)) (exists *bool, how string, err error) {
	reads := func(on string) bool { return c.keeps("getAgent", on) && c.keeps("listAgents", on) }
	if !reads(policy.Named(policy.Agent, name)) {
		return nil, "", nil
	}
	how = "add an agent named " + name + ": POST /api/v0/agents"
	if a.cfg.Agents == nil {
		return shown(false), how, nil
	}
	ag, ok := a.cfg.Agents.Named(name)
	if !ok {
		return shown(false), how, nil
	}
	if ag.Name != name {
		// Named ignores case, and a key's lines do not: this agent is another
		// name to them. One c may not read is not told of here either.
		if reads(agentNamed(ag)) {
			how = "an agent is named " + ag.Name + ": write the name so in the file"
		}
		return shown(false), how, nil
	}
	if how = a.saved(c, ag, found).Why; how != "" {
		return shown(true), how, nil
	}
	have, err := found()
	if err == nil && !have[ag.Harness] {
		how = "no connected runner reports its harness, " + ag.Harness + ": install it on a runner's machine"
	}
	return shown(true), how, err
}

// plannedIntegration says whether the integration name is added and ready, and
// when it is not, how to get it there. ready is nil when c may not read it.
func (a *API) plannedIntegration(c *caller, name string) (ready *bool, how string, err error) {
	on := policy.Named(policy.Integration, name)
	if !c.keeps("getIntegration", on) || !c.keeps("listIntegrations", on) {
		return nil, "", nil
	}
	if rec, ok := a.cfg.Integrations.Get(name); ok { // a nil store has none
		st, err := a.keptState(c, rec)
		return shown(st.Ready), st.Why, err
	}
	p, ok := a.cfg.Packages.Get(packages.KindIntegration, name)
	if !ok {
		return shown(false), "no integration package has this name; GET /api/v0/packages?kind=integration lists them", nil
	}
	how = `add it: POST /api/v0/integrations {"from":{"package":"` + name + `"}}`
	if p.Needs != nil && p.Needs.Secret != nil {
		how += ". " + p.Needs.Secret.How
	}
	return shown(false), how, nil
}
