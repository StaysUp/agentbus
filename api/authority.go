package api

// The one check. Every token resolves to a grant at one door (api.go,
// authorized): a key's chain (its lines and those of every key above it), or
// a turn's (the chain of the key it acts with, as it was when the turn
// started). Every route names its action (route.op), the type of object it
// acts on (route.res) and where it acts (route.at). The door (allow) asks
// policy.Decide whether the action may happen on the object the path names,
// and the grant's reach whether it holds the place. No route branches on what
// kind of token it was sent, and nothing but Decide says what a grant may do
// (DESIGN_policy.md, section 5). A route whose body names the object asks
// Decide again in its handler, about it (caller.decide); a list asks about
// each item (caller.keeps). A thing inside a session (a turn, its events, an
// on, a held call) is asked once, on its session.
//
// Every refusal by Decide is answered with one 403 shape and recorded once as
// action.refused (refuse).
//
// A call through an integration is one action, use, on Integration::<name>, at
// the level of the call's kind (integrations.go, useOf).
//
// Where a turn reaches is still its mode's until 0.7.4 (agentLimits): a
// Direct turn reaches every workspace, a Copy or Sandbox turn its own
// workspace and the workspaces its session made, and never applies. A turn
// is also held to the owner's command and tool rules and the cost cap, by
// the rules it took when it started (rulesOf), the same rules its commands
// and tools are held to at the gateway, so a change of the permissions
// applies from the turn after (O2.4).

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/settings"
)

// Where a route acts (route.at), so the door can ask the grant about it.
const (
	// atControl: control's state as a whole, every workspace, such as the
	// list of all sessions, the event stream, the approvals or the settings.
	// The zero value, so a new route is for a grant of every workspace until
	// it says where it acts.
	atControl = iota
	// atNothing: no workspace's data, such as the saved agents.
	atNothing
	// atSession: {id} is a session.
	atSession
	// atSessionQuery: the session query names the session. Absent, the
	// request is on every session, and a grant that does not reach every
	// workspace is narrowed to its own session: the query is set to it.
	atSessionQuery
	// atTurn: {id} is a turn, of the session query's session when sent, else
	// of the turn's newest.
	atTurn
	// atJob: {id} is a turn with a job, in the job's session, to stop.
	atJob
	// atWorkspace: {id} is a workspace.
	atWorkspace
	// atBody: the body names the place, and the handler asks the grant's
	// reach, and Decide about the resource the body names: start a turn,
	// ons, the files, the tool list, a new session or workspace.
	atBody
	// atList: a list of many workspaces' items, such as the sessions. The
	// handler keeps each item the grant's policy lets it read and its reach
	// holds (caller.keeps).
	atList
)

// callerKey carries a request's caller from the door to its handler.
type callerKey struct{}

// caller is a request's grant as the door resolved it, with the limits it
// carries and the rules it is held to.
type caller struct {
	run.Grant
	limits limits
	// rules are the permissions the grant's turn took at its start; the
	// defaults for a grant no rule holds (the owner's own token).
	rules settings.Policy
}

// callerOf is r's caller. A request the door did not pass holds no grant: it
// may do nothing.
func callerOf(r *http.Request) *caller {
	if c, ok := r.Context().Value(callerKey{}).(*caller); ok {
		return c
	}
	return &caller{limits: noLimits{}, rules: settings.DefaultPolicy()}
}

// actor is who acts through c, as the record names it: the agent's turn, or
// the owner when c is the owner's own hand.
func (c *caller) actor() *queue.By {
	if c.Turn == "" {
		// The person, through the API key named from control's table
		// (never from the request).
		return &queue.By{Kind: event.ByPerson, KeyID: c.KeyID, KeyName: c.KeyName}
	}
	return &queue.By{Kind: event.ByAgent, Session: c.Session, Turn: c.Turn, Agent: c.Agent}
}

// origin is the origin of what c makes (a session, a workspace): the agent's
// turn that made it, or none for the owner's own.
func (c *caller) origin() *event.Origin {
	if c.Turn == "" {
		return nil
	}
	return &event.Origin{Kind: event.OriginAsked, Session: c.Session, Turn: c.Turn}
}

// everywhere says c's reach holds every workspace, so a list needs no
// filter by place (its policy still decides each item: keeps).
func (c *caller) everywhere() bool {
	every, err := c.May("", run.Everywhere)
	return err == nil && every
}

// reaches says c's reach holds w, for a list's filter: an item a reach does
// not hold is left out. A reach that refuses with its own words (a switch
// that is off) only leaves the item out.
func (c *caller) reaches(w run.Where) (bool, error) {
	ok, err := c.May("", w)
	var why *refusal
	if errors.As(err, &why) {
		return false, nil
	}
	return ok, err
}

// keeps says a list keeps an item: c's policy lets it do action (the list's
// op) on the object on, the item (policy.Named), and c's reach holds w
// (Nowhere for an item of no place). An item left out is not recorded as a
// refusal: the list was allowed, and shows what it may.
func (c *caller) keeps(action, on string, w run.Where) (bool, error) {
	if !c.Decide(policy.Ask{Action: action, On: on}).Allow {
		return false, nil
	}
	if w.None() || c.everywhere() {
		return true, nil
	}
	return c.reaches(w)
}

// decide asks policy.Decide whether c may do action on the object on ("" for
// an untyped action), for a handler that finds it in the body or the record:
// it says yes, or answers 403, records action.refused, and says no.
func (c *caller) decide(a *API, w http.ResponseWriter, action, on string) bool {
	return c.decideAsk(a, w, policy.Ask{Action: action, On: on})
}

func (c *caller) decideAsk(a *API, w http.ResponseWriter, ask policy.Ask) bool {
	d := c.Decide(ask)
	if !d.Allow {
		a.refuse(w, c, ask, d)
	}
	return d.Allow
}

// inSessionOn is the object a thing of session is asked as: the session
// itself, or, for a thing of no session, no typed object.
func inSessionOn(session string) string {
	if session == "" {
		return ""
	}
	return policy.Named(policy.Session, session)
}

// decideIn is decide of a thing of session: its session decides it, once.
// Every route whose object belongs to a session asks through it, at the door
// or in its handler (route.in, TestEveryRouteAsksItsSession).
func (c *caller) decideIn(a *API, w http.ResponseWriter, action, session string) bool {
	return c.decide(a, w, action, inSessionOn(session))
}

// keepsIn says a list or a stream keeps an item of session, or of none. An
// item left out is not recorded as a refusal.
func (c *caller) keepsIn(action, session string) bool {
	return c.Decide(policy.Ask{Action: action, On: inSessionOn(session)}).Allow
}

// The sides of a refusal: whose act was refused.
const (
	// sideAsker: a key acting for itself, or a turn asking for a turn.
	sideAsker = "asker"
	// sideAgent: a turn's own action.
	sideAgent = "agent"
)

// refuse answers a refusal by policy.Decide with 403, in one shape: the
// action, the object, the line and the key that hold it, whose act it was and
// the chain. It records the same as an action.refused event, a refused read too,
// but for one like it within a minute (refusalCounts). The line is the policy's own words and the object a name the route
// checked: neither quotes a header, and no secret is in either.
func (a *API) refuse(w http.ResponseWriter, c *caller, ask policy.Ask, d policy.Decision) {
	a.recordRefusal(c, ask, d, "")
	writeJSON(w, http.StatusForbidden, a.refusalOf(c, ask, d))
}

// refusalOf is the body of refuse's answer.
func (a *API) refusalOf(c *caller, ask policy.Ask, d policy.Decision) Error {
	what := ask.Action
	if what == policy.Use {
		_, name, _ := strings.Cut(ask.On, "::")
		what = "use " + name + " at level " + ask.Level.String()
	}
	why := d.Rule
	switch {
	case d.Key == "":
	case strings.HasPrefix(d.Rule, d.Key+" forbid "):
		why = d.Key + " forbids it"
	case strings.HasSuffix(d.Rule, ": no allow matches"):
		why = d.Key + " does not allow it"
	}
	out := Error{Error: a.calls(c) + " may not " + what + ": " + why + ".", Action: ask.Action, On: ask.On, Rule: d.Rule, Side: sideAsker}
	if c.Turn != "" && ask.Action != "startTurn" {
		out.Side = sideAgent
	}
	for i := len(c.Chain) - 1; i >= 0; i-- {
		out.Chain = append(out.Chain, c.Chain[i].Key)
	}
	return out
}

// calls is c by name, for a sentence: its agent's, or its key's.
func (a *API) calls(c *caller) string {
	if c.Turn == "" {
		if c.KeyName != "" {
			return "The key " + c.KeyName
		}
		return "This caller"
	}
	if a.cfg.Agents != nil && c.Agent != "" {
		if ag, err := a.cfg.Agents.Get(c.Agent); err == nil && ag.Name != "" {
			return ag.Name
		}
	}
	return "This turn"
}

// recordRefusal records a refusal by policy.Decide as action.refused, for
// refuse, and for a route that answers without the refused part, such as a
// models list asked to refresh that serves what is kept. tool is the call of a use,
// such as github_git_push, or "".
func (a *API) recordRefusal(c *caller, ask policy.Ask, d policy.Decision, tool string) {
	if a.cfg.Store == nil {
		return
	}
	r := a.refusalOf(c, ask, d)
	who, kind := c.Turn, ""
	if who == "" {
		who = c.KeyID
	}
	if ask.Action == policy.Use {
		kind = "tool:" + ask.Level.String()
	}
	a.refused.note(a.cfg.Now(), func(left int) error {
		return a.recordChanged(event.Event{Kind: event.ActionRefused, Action: r.Action, Resource: r.On, Rule: r.Rule, PolicySide: r.Side, PolicyChain: r.Chain, ToolName: tool, IntegrationKind: kind, Repeats: left, By: jobs.EventBy(c.actor())},
			"action.refused action=%s", ask.Action)
	}, who, r.Action, r.On, r.Rule, tool, kind)
}

// toolRules are c's allow, ask and forbid lists, as the tool gate reads them.
func (c *caller) toolRules() gateway.Rules {
	return gateway.Rules{Allow: c.rules.Allow, Ask: c.rules.Ask, Forbid: c.rules.Forbid}
}

// lists says a tool on rt is in the list c sees: a route c's policy may
// call on some resource (askOf with no place known: every item of its
// type) and whose place c's reach may hold. Only discovery: the route
// decides each call.
func (c *caller) lists(rt *route) bool {
	if c.limits.route(rt, c.rules) != "" {
		return false
	}
	res := ""
	if rt.res != "" {
		res = policy.Every(rt.res)
	}
	if !c.Decide(policy.Ask{Action: rt.asks(), On: res}).Allow {
		return false
	}
	if rt.op == "applyWorkspace" && !c.appliesAnywhere() {
		return false
	}
	if c.everywhere() {
		return true
	}
	return rt.at != atControl
}

// limits are the limits a mode sets on whoever acts with a grant, beyond what
// its policy decides: its reach, and what a request's body may ask of it.
type limits interface {
	run.Reach
	// route says why the grant may not call rt at all under rules, or "".
	route(rt *route, rules settings.Policy) string
	// gated says the grant's tool calls are held to its rules (toolgate.go).
	gated() bool
	// ask checks a POST /api/v0/turns body, and gives the links of the job
	// it makes. ok false has answered.
	ask(a *API, w http.ResponseWriter, rules settings.Policy, body *TurnRequest) (links queue.Links, ok bool)
	// watch checks a POST /api/v0/ons body, and gives the session the
	// replies go to, who made the on, and whether its deliveries are held to
	// the caller's caps. ok false has answered.
	watch(a *API, w http.ResponseWriter, body *OnRequest) (to string, maker queue.Maker, held bool, ok bool)
	// removeOn checks the grant may remove on id. ok false has answered.
	removeOn(a *API, w http.ResponseWriter, id string) bool
	// machines is the machine reach of the grant, for what is a machine's
	// rather than a workspace's (its folders, its home): every machine, one
	// machine (a Direct session's), or only the folders of its own workspace
	// (a Copy session's).
	machines(a *API) (machineReach, error)
	// makes checks a workspace the body asks for. ok false has answered.
	makes(a *API, w http.ResponseWriter, body *WorkspaceRequest) bool
	// home is the workspace a session opens in when the body names none, or
	// "" when the grant has none. ok false has answered.
	home(a *API, w http.ResponseWriter) (ids.WorkspaceID, bool)
}

// noLimits are the owner's own: none.
type noLimits struct{}

func (noLimits) Holds(string, run.Where) (bool, error) { return true, nil }
func (noLimits) route(*route, settings.Policy) string  { return "" }
func (noLimits) gated() bool                           { return false }
func (noLimits) ask(*API, http.ResponseWriter, settings.Policy, *TurnRequest) (queue.Links, bool) {
	return queue.Links{}, true
}
func (noLimits) watch(_ *API, w http.ResponseWriter, body *OnRequest) (string, queue.Maker, bool, bool) {
	if body.Session == "" {
		writeError(w, http.StatusBadRequest, "session is required: where to deliver the replies")
		return "", queue.Maker{}, false, false
	}
	return body.Session, queue.Maker{}, false, true
}
func (noLimits) removeOn(*API, http.ResponseWriter, string) bool { return true }
func (noLimits) machines(*API) (machineReach, error)             { return machineReach{every: true}, nil }
func (noLimits) makes(*API, http.ResponseWriter, *WorkspaceRequest) bool {
	return true
}
func (noLimits) home(*API, http.ResponseWriter) (ids.WorkspaceID, bool) { return "", true }

// folder is the whole disk: the owner's file routes name any path, under no
// rule.
func (noLimits) folder(*API, http.ResponseWriter, *http.Request, string, string) (string, bool, *gateway.Rules, bool) {
	return "/", false, nil, true
}

// agentLimits are an agent turn's: the limits of tokens.go, read under the
// rules the turn took at its start.
type agentLimits struct {
	a     *API
	g     run.Grant
	rules settings.Policy
}

// Holds is the agent's reach (limit 1), the same for every class. A session
// is in it when it is the agent's own or its workspace is (inAuthority). A
// workspace is in it when it is in the agent's authority (readsWorkspace): for
// a Copy or Sandbox turn its own workspace and those its session made, for a
// Direct turn every workspace, as for the person. Applying one also takes
// mayApply.
func (l agentLimits) Holds(op string, w run.Where) (bool, error) {
	switch {
	case w.Every():
		// A Direct turn reaches every workspace, as the person does. An
		// apply is decided per workspace, where the Agents may apply switch
		// is read (mayApply).
		return l.g.Direct() && op != "applyWorkspace", nil
	case w.Workspace != "":
		in, err := l.a.readsWorkspace(l.g, w.Workspace)
		if err != nil || !in {
			return false, err
		}
		if op == "applyWorkspace" {
			own, err := l.a.ownWorkspace(l.g, string(w.Workspace))
			if err != nil {
				return false, err
			}
			if why := mayApply(l.g, l.rules, own); why != "" {
				return false, refused(why)
			}
		}
		return true, nil
	}
	return l.a.inAuthority(l.g, w.Session)
}

// turnApplyWalled is the refusal of an apply to a Copy or Sandbox turn.
const turnApplyWalled = "a Copy or Sandbox turn never applies: its work reaches the folder when you, or a Direct agent, apply it"

// mayApply says whether g may apply a workspace that stands to it as own
// (ownWorkspace), under rules, the rules g's turn took: "" when it may, else
// why not, in fixed wording. The rule is settings.MayApply: its mode decides. The
// owner's own token always may.
func mayApply(g run.Grant, rules settings.Policy, own int) string {
	switch {
	case g.Turn == "" || settings.MayApply(g.Policy.Mode, rules, own == madeBySession):
		return ""
	case !g.Direct():
		return turnApplyWalled
	}
	return turnSwitchedOff("apply a workspace's changes", "Agents may apply")
}

// appliesAnywhere says c may apply some workspace's changes, for its tool
// list: as mayApply says of a workspace its session made.
func (c *caller) appliesAnywhere() bool { return mayApply(c.Grant, c.rules, madeBySession) == "" }

func (agentLimits) route(rt *route, rules settings.Policy) string {
	if rt.toolsSwitch {
		if dec, _ := gateway.DecideTool(gateway.Rules{Allow: rules.Allow, Ask: rules.Ask, Forbid: rules.Forbid}, "tool:*"); dec == gateway.Refuse {
			return turnSwitchedOff("use the agentbus MCP tools", "AgentBus tools")
		}
	}
	return ""
}
func (agentLimits) gated() bool { return true }

func (l agentLimits) ask(a *API, w http.ResponseWriter, rules settings.Policy, body *TurnRequest) (queue.Links, bool) {
	return a.askChecks(w, l.g, body)
}

// inReach says session s is in the agent's reach, and has answered when it is
// not.
func (l agentLimits) inReach(w http.ResponseWriter, s string) bool {
	ok, err := l.a.inAuthority(l.g, s)
	switch {
	case err != nil:
		l.a.internal(w)
	case !ok:
		writeError(w, http.StatusForbidden, turnSessionRefused)
	}
	return err == nil && ok
}

// watch: an agent may watch a session in its reach (limit 1), its own too,
// and have the replies delivered to a session in its reach, its own when the
// body names none. Registering it is free; each turn it delivers is held to
// its caps as work its turn asked for (queue/asked.go, deliverResult).
func (l agentLimits) watch(a *API, w http.ResponseWriter, body *OnRequest) (string, queue.Maker, bool, bool) {
	to := body.Session
	if to == "" {
		to = l.g.Session
	}
	if !l.inReach(w, body.Filter.Session) || !l.inReach(w, to) {
		return "", queue.Maker{}, false, false
	}
	return to, queue.Maker{Session: l.g.Session, Turn: l.g.Turn}, true, true
}

// removeOn: an agent removes an on its own turn made, or one that delivers to
// a session in its reach (agentOn).
func (l agentLimits) removeOn(a *API, w http.ResponseWriter, id string) bool {
	on, err := a.cfg.Queue.GetOn(queue.DefaultTeam, id)
	switch {
	case errors.Is(err, queue.ErrNotFound):
		writeError(w, http.StatusNotFound, noOn)
		return false
	case err != nil:
		a.internal(w)
		return false
	}
	in, err := a.agentOn(l.g, on)
	switch {
	case err != nil:
		a.internal(w)
		return false
	case !in:
		writeError(w, http.StatusForbidden, turnOnRemoveRefused)
		return false
	}
	return true
}

// agentOn says on is an agent's with grant g, to list and to remove: a turn's
// on that g's own turn registered, or one that delivers to a session in g's
// reach. An on over the record is control's own (the built-in put-away): no
// agent's.
func (a *API) agentOn(g run.Grant, on queue.On) (bool, error) {
	if !queue.Delivers(on.Event) {
		return false, nil
	}
	if on.Maker.Turn == g.Turn && on.Maker.Session == g.Session {
		return true, nil
	}
	return a.inAuthority(g, on.Session)
}

// machines: a Direct turn reaches every machine, as the person does; a Copy
// or Sandbox turn reaches the folders of its own workspace only, never the
// machine's home.
func (l agentLimits) machines(a *API) (machineReach, error) {
	if l.g.Direct() {
		return machineReach{every: true}, nil
	}
	ownID, found, err := a.workspaceOf(l.g.Session)
	if err != nil || !found {
		return machineReach{}, err
	}
	own, found, err := a.cfg.Store.Workspace(ownID)
	if err != nil || !found {
		return machineReach{}, err
	}
	refs := map[string]bool{}
	for _, f := range own.Folders {
		if f.FolderRef != "" {
			refs[f.FolderRef] = true
		}
	}
	if own.FolderRef != "" {
		refs[own.FolderRef] = true
	}
	return machineReach{machine: a.machineOf(own), folders: refs}, nil
}

// machineReach is a grant's reach over what is a machine's: every machine;
// one machine, whole (folders nil); or, on that machine, only the folders
// named.
type machineReach struct {
	every   bool
	machine string
	folders map[string]bool
}

// folder says the reach holds the folder ref on machine.
func (m machineReach) folder(machine, ref string) bool {
	if m.every {
		return true
	}
	if m.machine == "" || machine != m.machine {
		return false
	}
	return m.folders == nil || m.folders[ref]
}

// home says the reach holds machine's home: the whole machine.
func (m machineReach) home(machine string) bool {
	return m.every || m.folders == nil && m.machine != "" && machine == m.machine
}

func (l agentLimits) makes(a *API, w http.ResponseWriter, body *WorkspaceRequest) bool {
	return a.workspaceAuthority(w, l.g, body)
}

// home: an ask opens its session beside the asker, in its own workspace.
func (l agentLimits) home(a *API, w http.ResponseWriter) (ids.WorkspaceID, bool) {
	ws, found, err := a.cfg.Store.WorkspaceOf(ids.SessionID(l.g.Session))
	if err != nil {
		a.internal(w)
		return "", false
	}
	if !found {
		writeError(w, http.StatusForbidden, "a turn token has no workspace to create a session in")
		return "", false
	}
	return ws, true
}

// refusal is a place a reach refuses with its own words, such as a switch
// that is off.
type refusal struct{ msg string }

func (e *refusal) Error() string { return e.msg }

func refused(msg string) error { return &refusal{msg} }

// callerFor is the caller grant g makes: its limits, and the rules it is held
// to. An agent turn's reach is its limits, worked out here, once per request,
// from the record and the rules its turn took: ForTurn leaves it to the door,
// so a grant with no reach gets an agent's limits. A key's grant, which
// reaches every workspace, has none. err is why the rules cannot be used.
func (a *API) callerFor(g run.Grant) (*caller, error) {
	c := &caller{Grant: g, rules: settings.DefaultPolicy(), limits: noLimits{}}
	switch {

	case g.Reach == nil:
		p, err := a.rulesOf(g)
		if err != nil {
			return nil, err
		}
		lim := agentLimits{a: a, g: g, rules: p}
		c.rules, c.limits, c.Reach = p, lim, lim
	}
	return c, nil
}

// allow is the one door: it asks policy.Decide whether r's grant may do rt's
// action on the object r names (askOf), and the grant's reach whether
// it holds the place rt acts in, and says why not. A grant that reaches every
// workspace needs no place. The request it returns carries the caller, for
// the handler. It may set the session query to the caller's own
// (atSessionQuery).
func (a *API) allow(w http.ResponseWriter, r *http.Request, rt *route, id string, g run.Grant) (*http.Request, bool) {
	c, err := a.callerFor(g)
	if err != nil {
		// A file that cannot be used refuses every turn token's request: a
		// token never runs without the policy the person wrote.
		writeError(w, http.StatusServiceUnavailable, turnPolicyBroken(err))
		return nil, false
	}
	if msg := c.limits.route(rt, c.rules); msg != "" {
		writeError(w, http.StatusForbidden, msg)
		return nil, false
	}
	// The session query's shape is checked for every grant: the resource
	// is read from it, and the place check below is skipped for a grant that
	// reaches everywhere.
	if rt.at == atSessionQuery {
		if _, _, ok := sessionQuery(w, r); !ok {
			return nil, false
		}
	}
	ask, session, ok := a.askOf(w, r, rt, id)
	switch {
	case !ok:
		return nil, false
	case rt.always:
	case rt.in == inWorkspace:
		if !a.decideWorkspace(w, c, rt.op, ids.WorkspaceID(id)) {
			return nil, false
		}
	case !c.decideAsk(a, w, ask):
		return nil, false
	}
	every, err := c.May(rt.op, run.Everywhere)
	if err != nil {
		a.internal(w)
		return nil, false
	}
	if !every && !a.within(w, r, rt, id, session, c) {
		return nil, false
	}
	return r.WithContext(context.WithValue(r.Context(), callerKey{}, c)), true
}

// within finds where request r on rt acts, asks c's reach whether it holds
// it, and says why not. session is the session of a turn route's turn, which
// askOf found.
func (a *API) within(w http.ResponseWriter, r *http.Request, rt *route, id, session string, c *caller) bool {
	refuse := func(msg string) bool {
		writeError(w, http.StatusForbidden, msg)
		return false
	}
	failed := func(err error) bool {
		if errors.Is(err, queue.ErrNotFound) {
			writeError(w, http.StatusNotFound, noTurn)
		} else {
			a.internal(w)
		}
		return false
	}
	var where run.Where
	outside := turnSessionRefused
	switch rt.at {
	case atControl:
		where, outside = run.Everywhere, turnWriteRefused
	case atNothing, atBody, atList:
		// atBody: the handler finds the place in the body and asks c.
		// atList: the handler leaves out what c's reach does not hold.
		where = run.Nowhere
	case atSession:
		where = run.InSession(id)
	case atSessionQuery:
		// allow has checked the query's shape: sent, it is one session id.
		q := r.URL.Query()
		switch {
		case q.Has("session"):
			where = run.InSession(q.Get("session"))
		case c.Session != "":
			q.Set("session", c.Session)
			r.URL.RawQuery = q.Encode()
			where = run.InSession(c.Session)
		default:
			where = run.Everywhere
		}
	case atTurn:
		where = run.InSession(session)
	case atJob:
		// The same reach as a read, so a child in a narrower copy cannot stop
		// work in its parent's folders.
		where, outside = run.InSession(session), turnStopRefused
	case atWorkspace:
		where = run.InWorkspace(ids.WorkspaceID(id))
	default:
		return refuse(turnWriteRefused)
	}
	ok, err := c.May(rt.op, where)
	if err == nil && !ok {
		ok, err = a.reviewReads(r, c, rt, id)
	}
	var why *refusal
	switch {
	case errors.As(err, &why):
		return refuse(why.msg)
	case err != nil:
		return failed(err)
	case !ok:
		return refuse(outside)
	}
	return true
}

// reviewRoutes are the reads a review session's turns hold of what it
// reviews beyond their own reach: the one turn, or the one workspace's
// unapplied set (SessionRequest.Reviews).
var reviewRoutes = map[string]bool{"getTurn": true, "turnDiff": true, "turnChanges": true, "turnRecord": true, "workspaceChanges": true}

// reviewReads says c's turn may read id through rt because its session
// reviews it: rt is one of reviewRoutes, and id is the turn its
// session.created names (of that turn's own session, when the query names
// one), or the workspace whose changes it reviews.
func (a *API) reviewReads(r *http.Request, c *caller, rt *route, id string) (bool, error) {
	if c.Session == "" || c.Turn == "" || rt.level != policy.Read || !reviewRoutes[rt.op] {
		return false, nil
	}
	turn, ws, err := a.cfg.Store.SessionReviews(c.Session)
	if err != nil {
		return false, err
	}
	switch rt.at {
	case atTurn:
		if turn == "" || turn != id {
			return false, nil
		}
		if q := r.URL.Query().Get("session"); q != "" {
			s, err := a.sessionOfTurn(id, "")
			if err != nil || s != q {
				return false, err
			}
		}
		return true, nil
	case atWorkspace:
		return ws != "" && ws == id, nil
	}
	return false, nil
}

// grantOwner is the owner id every grant names: the record's one owner.
func (a *API) grantOwner() ids.OwnerID {
	if a.cfg.Store == nil {
		return ""
	}
	return ids.OwnerID(a.cfg.Store.Owner())
}

// asks is the action rt is decided as: its op, or the one it names.
func (rt *route) asks() string {
	if rt.action != "" {
		return rt.action
	}
	return rt.op
}

// askOf is what the door asks Decide for request r on rt, and the session rt
// acts in: the object the path names (a session's {id}; a turn's session; a
// key's {id}, with its name; an agent's {id}, by its name; the session
// query), or every item of rt's type (policy.Every) for a list, a create or a
// route whose body names the item, whose handler then asks about the item
// itself; no object for a route on none. A workspace is asked by its sessions
// (decideWorkspace), not here. A turn the record and the queue do not hold is
// answered 404 here; ok is false once it has answered.
func (a *API) askOf(w http.ResponseWriter, r *http.Request, rt *route, id string) (ask policy.Ask, session string, ok bool) {
	ask.Action = rt.asks()
	failed := func(err error) (policy.Ask, string, bool) {
		if err == nil || errors.Is(err, queue.ErrNotFound) {
			writeError(w, http.StatusNotFound, noTurn)
		} else {
			a.internal(w)
		}
		return ask, "", false
	}
	in := func(session string) (policy.Ask, string, bool) {
		ask.On = inSessionOn(session)
		return ask, session, true
	}
	switch rt.at {
	case atSession:
		return in(id)
	case atTurn:
		asked := ""
		if q := r.URL.Query(); q.Has("session") {
			if vs := q["session"]; len(vs) != 1 {
				writeError(w, http.StatusForbidden, turnSessionRefused)
				return ask, "", false
			}
			asked = q.Get("session")
		}
		s, err := a.sessionOfTurn(id, asked)
		if err != nil || s == "" {
			return failed(err)
		}
		return in(s)
	case atJob:
		if a.cfg.Queue == nil {
			writeError(w, http.StatusNotFound, noTurns)
			return ask, "", false
		}
		j, err := a.cfg.Queue.JobByTurn(queue.DefaultTeam, id)
		if err != nil {
			return failed(err)
		}
		return in(string(j.Spec.Session))
	case atWorkspace:
		return ask, "", true
	case atSessionQuery:
		if q := r.URL.Query(); q.Has("session") {
			return in(q.Get("session"))
		}
	}
	switch {
	case rt.res == "":
	case rt.fresh:
		ask.On = policy.New(rt.res)
	case rt.in == inBody || rt.in == inItems, id == "" || !strings.Contains(rt.path, "{id}"), rt.res == policy.Model:
		// {id} of a route whose handler finds the session names an on or an
		// approval, not a session.
		ask.On = policy.Every(rt.res)
	case rt.res == policy.Agent:
		ask.On = a.agentResource(ids.AgentID(id))
	case rt.res == policy.KeyType:
		ask.On, ask.Also = a.keyNames(id)
	default:
		ask.On = policy.Named(rt.res, id)
	}
	return ask, "", true
}

// keyNames are key id as a line names it: by its id, and by its name when it
// is kept.
func (a *API) keyNames(id string) (on, also string) {
	on = policy.Named(policy.KeyType, id)
	if a.cfg.Keys != nil {
		if k, err := a.cfg.Keys.Key(queue.DefaultTeam, id); err == nil {
			also = policy.Named(policy.KeyType, k.Name)
		}
	}
	return on, also
}

// decideWorkspace asks policy.Decide whether c may do action on workspace ws:
// it holds its sessions' work (its changes, its applies), so each of them is
// asked, and one that refuses refuses it. A workspace of no session is no
// typed object: only a line with no on matches it. One read of the record
// names them.
func (a *API) decideWorkspace(w http.ResponseWriter, c *caller, action string, ws ids.WorkspaceID) bool {
	sessions, err := a.cfg.Store.SessionsIn(ws)
	if err != nil {
		a.internal(w)
		return false
	}
	if len(sessions) == 0 {
		return c.decideIn(a, w, action, "")
	}
	for _, s := range sessions {
		if !c.decideIn(a, w, action, s) {
			return false
		}
	}
	return true
}

// agentResource is saved agent id as a line names it: Agent::<name>. One
// that is not saved is named by its id, which its route then answers 404.
func (a *API) agentResource(id ids.AgentID) string {
	if a.cfg.Agents != nil {
		if ag, err := a.cfg.Agents.Get(id); err == nil && ag.Name != "" {
			return policy.Named(policy.Agent, ag.Name)
		}
	}
	return policy.Named(policy.Agent, string(id))
}

// inSession is where a route's resource sits among sessions (route.in), so
// the rule that a rule on a session holds for everything in it has one place
// per route to be read from.
type inSession uint8

const (
	// inUnset: the route says nothing; the table's check refuses it.
	inUnset inSession = iota
	// inNone: the route is decided on no session (a key, an agent, a setting,
	// a runner, a transport whose calls are routes; startTurn, which is
	// decided on the agent it starts, in a session that goes on too).
	inNone
	// inPath: its {id} is a session; the door asks Session::{id}.
	inPath
	// inTurn: its {id} is a turn; the door asks its session.
	inTurn
	// inQuery: the session query; the door asks the session it names, and
	// without one the handler leaves out each item of a session it may not
	// read (caller.keepsIn).
	inQuery
	// inBody: the body or the record names the session; the handler asks
	// (caller.decideIn).
	inBody
	// inItems: a list; the handler leaves out each item of a session it may
	// not read (caller.keepsIn, caller.keeps).
	inItems
	// inWorkspace: its {id} is a workspace; the door asks every session of it
	// (decideWorkspace).
	inWorkspace
)

// String is in as the description names it (x-agentbus-session).
func (in inSession) String() string {
	return [...]string{"", "none", "path", "turn", "query", "body", "items", "workspace"}[in]
}
