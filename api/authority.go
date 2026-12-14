package api

// The one check. Every token resolves to a grant at one door (api.go,
// authorized): its owner's authority, minus the limits the owner set for the
// agent it acts through (SOUL v5 principle 8). Every route names the one class
// it needs (route.action) and where it acts (route.at). The door (allow) asks
// the grant one question, may this action happen in this place
// (run.Grant.May), and the grant answers. No route branches on what kind of
// token it was sent.
//
// Every grant holds the classes its policy gives (run.FromPolicy, from
// policy.LimitsOf, the function the turn's wall comes from too). The
// person's Direct keys hold every class everywhere, with no limits
// (noLimits). Copy and Sandbox keys reach their creations (keyLimits).
// An agent turn's policy is its job's (jobs.TurnGrant): nothing
// else about a turn decides what it may do. Its reach is worked out here
// (agentLimits).
//
// A Direct turn holds the person's grant, with no exception (his call,
// 2026-12-10): every class, managing AgentBus included, in every workspace.
// A Copy or Sandbox turn may do what its owner may, narrowed by three things
// (O2.3, his call 2026-11-25):
//
//  1. Its policy: where it reaches (agentLimits.Holds) and whether it applies
//     (mayApply). A Copy or Sandbox turn reaches its own workspace and the
//     workspaces its session made, and never applies.
//  2. The owner's brakes: the command and tool rules (with the folder grants
//     a person gave by answering a hold), and the cost cap.
//     The Agents may apply switch and the limits hold a Direct turn too.
//  3. It never changes its own brakes: no admin class (run.ActAdmin), so no
//     writing the permissions, the settings, the instructions, the saved
//     agents or the tools, no keys or sign-ins, and no answering an approval.
//
// Every 403 an agent can get names one of the three; authority_test.go fails on
// a refusal that does not (TestAgentRefusalsAreTheThree).
//
// An agent turn's limits are decided by the rules the turn took when it
// started (rulesOf), the same rules its commands and tools are held to at the
// gateway, so a change of the permissions applies from the turn after (O2.4).

import (
	"context"
	"errors"
	"net/http"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/ids"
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
	// atBody: the body names the place, and the handler asks the grant:
	// start a turn, ons, the files, the tool list, a new session or workspace.
	atBody
	// atList: a list of many workspaces' items, such as the sessions. A grant
	// that does not reach every workspace sees the items its reach holds: the
	// handler keeps each one the grant may read (caller.reaches).
	atList
	// atMachine acts on a machine's disk, beyond a workspace.
	atMachine
	// atApprovals is the list of held calls, filtered by session reach. A
	// turn may inspect its own holds; an API key must manage AgentBus.
	atApprovals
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

// everywhere says c reaches every workspace for act, so a list needs no
// filter.
func (c *caller) everywhere(act run.Action) bool {
	every, err := c.May(act, run.Everywhere)
	return err == nil && every
}

// reaches says c may read at w, for a list's filter: an item a reach does not
// hold is left out. A reach that refuses with its own words (a switch that is
// off) only leaves the item out.
func (c *caller) reaches(w run.Where) (bool, error) {
	ok, err := c.May(run.ActRead, w)
	var why *refusal
	if errors.As(err, &why) {
		return false, nil
	}
	return ok, err
}

// toolRules are c's allow, ask and forbid lists, as the tool gate reads them.
func (c *caller) toolRules() gateway.Rules {
	return gateway.Rules{Allow: c.rules.Allow, Ask: c.rules.Ask, Forbid: c.rules.Forbid}
}

// lists says a tool on rt is in the list c sees: a route c's grant may call,
// with no place known yet. Only discovery: the route decides each call.
func (c *caller) lists(rt *route) bool {
	if c.limits.route(rt, c.rules) != "" || !c.Actions.Has(rt.action) {
		return false
	}
	if rt.action == run.ActApply && !c.appliesAnywhere() {
		return false
	}
	if every, _ := c.May(rt.action, run.Everywhere); every {
		return true
	}
	return rt.at != atControl
}

// limits are the limits the owner set on whoever acts with a grant, beyond the
// grant's classes: its reach, and what a request's body may ask of it.
type limits interface {
	run.Reach
	// route says why the grant may not call rt at all under rules, or "".
	route(rt *route, rules settings.Policy) string
	// refusal is the 403 for a class the grant does not hold.
	refusal() string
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

func (noLimits) Holds(run.Action, run.Where) (bool, error) { return true, nil }
func (noLimits) route(*route, settings.Policy) string      { return "" }
func (noLimits) refusal() string                           { return turnWriteRefused }
func (noLimits) gated() bool                               { return false }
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
func (l agentLimits) Holds(act run.Action, w run.Where) (bool, error) {
	switch {
	case w.Every():
		// A Direct turn reaches every workspace, as the person does. An
		// apply is decided per workspace, where the Agents may apply switch
		// is read (mayApply).
		return l.g.Direct() && act != run.ActApply, nil
	case w.Workspace != "":
		in, err := l.a.readsWorkspace(l.g, w.Workspace)
		if err != nil || !in {
			return false, err
		}
		if act == run.ActApply {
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
func (agentLimits) refusal() string { return turnWriteRefused }
func (agentLimits) gated() bool     { return true }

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
	if g.KeyID != "" && policy.LimitsOf(g.Policy).OwnOnly {
		return (keyLimits{a: a, g: g}).on(on)
	}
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
	every bool
	// register permits checking a typed existing folder, never browsing its disk.
	register bool
	// byMachine holds a key's own workspaces' folder references on each machine.
	byMachine map[string]map[string]bool
	machine   string
	folders   map[string]bool
}

func (m machineReach) registers(machine string) bool { return m.register || m.home(machine) }

// folder says the reach holds the folder ref on machine.
func (m machineReach) folder(machine, ref string) bool {
	if m.byMachine != nil {
		return m.byMachine[machine][ref]
	}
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
// so a grant with no reach gets an agent's limits. The owner's grant, which
// reaches every workspace, has none. err is why the rules cannot be used.
func (a *API) callerFor(g run.Grant) (*caller, error) {
	c := &caller{Grant: g, rules: settings.DefaultPolicy(), limits: noLimits{}}
	switch {

	case g.KeyID != "" && policy.LimitsOf(g.Policy).OwnOnly:
		lim := keyLimits{a: a, g: g}
		c.limits, c.Reach = lim, lim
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

// allow is the one door: it asks r's grant whether it may do rt's action
// where rt acts, and says why not. A grant that may do the action in every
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
	if !c.Actions.Has(rt.action) {
		writeError(w, http.StatusForbidden, c.limits.refusal())
		return nil, false
	}
	// The session query's shape is checked for every grant, the owner's too:
	// the place check below is skipped for a grant that reaches everywhere.
	if rt.at == atSessionQuery {
		if _, _, ok := sessionQuery(w, r); !ok {
			return nil, false
		}
	}
	every, err := c.May(rt.action, run.Everywhere)
	if err != nil {
		a.internal(w)
		return nil, false
	}
	if !every && !a.within(w, r, rt, id, c) {
		return nil, false
	}
	return r.WithContext(context.WithValue(r.Context(), callerKey{}, c)), true
}

// within finds where request r on rt acts, asks c whether it may do the
// route's action there, and says why not.
func (a *API) within(w http.ResponseWriter, r *http.Request, rt *route, id string, c *caller) bool {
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
	if c.KeyID != "" && policy.LimitsOf(c.Policy).OwnOnly {
		outside = keyReachRefused
	}
	switch rt.at {
	case atControl:
		where, outside = run.Everywhere, turnWriteRefused
	case atNothing, atBody, atList, atMachine, atApprovals:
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
		session := ""
		if q := r.URL.Query(); q.Has("session") {
			if vs := q["session"]; len(vs) != 1 {
				return refuse(turnSessionRefused)
			}
			session = q.Get("session")
		}
		s, err := a.sessionOfTurn(id, session)
		switch {
		case err != nil:
			return failed(err)
		case s == "":
			writeError(w, http.StatusNotFound, noTurn)
			return false
		}
		where = run.InSession(s)
	case atJob:
		if a.cfg.Queue == nil {
			return failed(queue.ErrNotFound)
		}
		j, err := a.cfg.Queue.JobByTurn(queue.DefaultTeam, id)
		if err != nil {
			return failed(err)
		}
		// The same reach as a read, so a child in a narrower copy cannot stop
		// work in its parent's folders.
		where, outside = run.InSession(string(j.Spec.Session)), turnStopRefused
	case atWorkspace:
		where = run.InWorkspace(ids.WorkspaceID(id))
	default:
		return refuse(turnWriteRefused)
	}
	ok, err := c.May(rt.action, where)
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
	if c.Session == "" || c.Turn == "" || rt.action != run.ActRead || !reviewRoutes[rt.op] {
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
