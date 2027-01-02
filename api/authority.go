package api

// The one check. Every token resolves to a grant at one door (api.go,
// authorized): a key's chain (its lines and those of every key above it), or
// a turn's (the chain of the key it acts with, as it was when the turn
// started). Every route names its action (route.op), the type of object it
// acts on (route.res) and where the door finds its session (route.at). The
// door (allow) asks policy.Decide whether the action may happen on the object
// the path names. No route branches on what kind of token it was sent, and
// nothing but Decide says what a grant may do (DESIGN_policy.md, section 5).
// A route whose body names the object asks Decide again in its handler, about
// it (caller.decide); a list asks about each item (caller.keeps). A thing
// inside a session (a turn, its events, an on) is asked once, on its session.
//
// Every refusal by Decide is answered with one 403 shape and recorded once as
// action.refused (refuse).
//
// A call through an integration is one action, use, on Integration::<name>, at
// the level of the call's kind (integrations.go, useOf).
//
// A turn works in a folder of the person's or in none (run.Grant.InFolder). One
// that works in none, in scratch, puts work only in its own scratch and the
// workspaces its session made (worksIn), and has no folder of a machine
// (agentLimits.machines).

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
)

// Where the door finds the session a route acts in (route.at).
const (
	// atNone: nowhere in the path or the query. The route is of no session, or
	// its handler finds each one in the body, the record or a list.
	atNone = iota
	// atSession: {id} is a session.
	atSession
	// atSessionQuery: the session query names the session. Absent, the
	// request is on every session, and the handler leaves out each item of
	// one the caller may not read.
	atSessionQuery
	// atTurn: {id} is a turn, of the session query's session when sent, else
	// of the turn's newest.
	atTurn
	// atJob: {id} is a turn with a job, in the job's session, to stop.
	atJob
	// atWorkspace: {id} is a workspace.
	atWorkspace
	// atRun: {id} is a run of an automation. It is of no session: the door
	// asks about its automation.
	atRun
	// atMachine: the route lists machines, or reads the one {id} names. The handler keeps
	// those the caller's lines let it read (runnersFor).
	atMachine
)

// callerKey carries a request's caller from the door to its handler.
type callerKey struct{}

// caller is a request's grant as the door resolved it, with the limits it
// carries.
type caller struct {
	run.Grant
	limits limits
	// sight is what the request has read of who made things (sight.go). Without it
	// a caller that is no root sees no one's.
	sight *sight
	// at is the automation the route's path names, read once by the door: a name may be
	// another's a moment later. nil when there is none.
	at *automation
	// step, for the caller of a step of an automation's run (reactor.go).
	step *stepOf
	// from is what causes what the caller makes, beside its turn: the run of a step,
	// or a due timer's on.
	from queue.Cause
	// saved says that what it is told goes into the record, where others read it: a
	// step's caller and a due timer's. So it is told no key and no agent (endedWhy,
	// refusalOf).
	saved bool
}

// maker is who c is to an on it registers. One a key registers is made by that
// key: what it delivers is made by it too, and goes with it when it is revoked
// (queue.Live).
func (c *caller) maker() queue.Maker {
	key := ""
	if c.Turn == "" {
		key = c.Acts
	}
	return queue.MakerOf(c.cause(), c.Session, c.Turn, key).Through(c.SignIn)
}

// ownersOf are the keys a session c opens belongs to.
func (a *API) ownersOf(c *caller) ([]string, error) {
	if a.cfg.Queue == nil {
		return nil, nil
	}
	return a.cfg.Queue.Owners(queue.DefaultTeam, c.maker())
}

// cause is what causes what c makes. This, runCause and timerCause are where a
// queue.Cause is made (queue/carries.go).
func (c *caller) cause() queue.Cause {
	by := c.from
	by.Turns = append([]string{c.Turn, c.KeyID}, by.Turns...)
	return by
}

// runCause is what is below runs, the run of or those above it: a step of it is
// below them all, and its result as far as the run itself. The run's automation is
// on the way there.
func (a *API) runCause(of *event.Automation, runs []string) (queue.Cause, error) {
	keys, err := a.runKeys(runs)
	return queue.Cause{Runs: runs, Via: append([]string{of.Name}, of.Via...), Owners: keys}, err
}

// timerCause is what caused the turn or the run firing f starts: whatever its on
// is below. A turn whose end it is, it only follows.
func timerCause(f queue.Firing) queue.Cause {
	return queue.Cause{Ons: []string{f.On}, After: []string{f.Turn}}
}

// callerOf is r's caller. A request the door did not pass holds no grant: it
// may do nothing.
func callerOf(r *http.Request) *caller {
	if c, ok := r.Context().Value(callerKey{}).(*caller); ok {
		return c
	}
	return &caller{limits: noLimits{}}
}

// actor is who acts through c, as the record names it: the agent's turn, or
// the owner when c is the owner's own hand.
func (c *caller) actor() *queue.By {
	if c.Turn == "" {
		// The person, through the API key named from control's table
		// (never from the request), and the sign-in of it, if one.
		return queue.PersonBy(c.cause(), c.KeyID, c.KeyName, c.SignIn)
	}
	return queue.AgentBy(c.cause(), c.Session, c.Turn, c.Agent)
}

// origin is the origin of what c makes (a session, a workspace): the agent's
// turn that made it, the step of a run that did, or none for the owner's own.
func (c *caller) origin() *event.Origin {
	if s := c.step; s != nil {
		return event.StepOrigin(s.Automation, s.Run, s.StepAsk.Step.Step, c.Session, c.Turn)
	}
	if c.Turn == "" {
		return nil
	}
	return &event.Origin{Kind: event.OriginAsked, Session: c.Session, Turn: c.Turn}
}

// keeps says a list keeps an item: c's policy lets it do action (the list's
// op) on the object of, the item. An item left out is not
// recorded as a refusal: the list was allowed, and shows what it may.
func (c *caller) keeps(action string, of object) bool {
	return c.Decide(question{do: action, of: of}).Allow
}

// decide asks policy.Decide whether c may do action on the object of (the zero one for
// an untyped action), for a handler that finds it in the body or the record:
// it says yes, or answers 403, records action.refused, and says no.
func (c *caller) decide(a *API, w http.ResponseWriter, action string, of object) bool {
	return c.decideAsk(a, w, question{do: action, of: of})
}

func (c *caller) decideAsk(a *API, w http.ResponseWriter, ask question) bool {
	return c.decideOr(a, w, ask, notThere(ask))
}

// decideOr is decideAsk, with what is answered when c does not see the thing.
func (c *caller) decideOr(a *API, w http.ResponseWriter, ask question, missing string) bool {
	d := c.Decide(ask)
	if c.failed() != nil {
		a.internal(w)
		return false
	}
	if !d.Allow {
		a.refuseOr(w, c, ask, d, missing)
	}
	return d.Allow
}

// decideIn is decide of a thing of session: its session decides it, once.
// Every route whose object belongs to a session asks through it, at the door
// or in its handler (route.in, TestEveryRouteAsksItsSession).
func (c *caller) decideIn(a *API, w http.ResponseWriter, action, session string) bool {
	return c.decide(a, w, action, c.session(session))
}

// keepsIn says a list or a stream keeps an item of session, or of none. An
// item left out is not recorded as a refusal.
func (c *caller) keepsIn(action, session string) bool {
	return c.keeps(action, c.session(session))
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
//
// A thing the caller does not see (d.Hidden) is answered 404, in the words of one that
// is not there, so the answer tells nobody of a thing their key hides. It is recorded
// the same.
func (a *API) refuse(w http.ResponseWriter, c *caller, ask question, d policy.Decision) {
	a.refuseOr(w, c, ask, d, notThere(ask))
}

func (a *API) refuseOr(w http.ResponseWriter, c *caller, ask question, d policy.Decision, missing string) {
	a.recordRefusal(c, ask, d, "")
	if d.Hidden {
		writeError(w, http.StatusNotFound, missing)
		return
	}
	writeJSON(w, http.StatusForbidden, a.refusalOf(c, ask, d))
}

// notThere is what a route answers for a thing of ask's type that is not there.
func notThere(ask question) string {
	switch typ, _, _ := strings.Cut(ask.of.words, "::"); typ {
	case policy.Agent:
		return noAgent
	case policy.Automation:
		return noAutomation
	case policy.KeyType:
		return noKey
	case policy.Machine:
		return noMachine
	}
	return noSuchSession
}

// refusalOf is the body of refuse's answer. The line of a key c may not read is not quoted:
// only that key's id is told. The record keeps it (recordRefusal).
func (a *API) refusalOf(c *caller, ask question, d policy.Decision) Error {
	what := ask.do
	if what == policy.Use {
		_, name, _ := strings.Cut(ask.of.words, "::")
		what = "use " + name + " at level " + ask.level.String()
	}
	if d.Key != "" && !a.seenBy(c).names("key", d.Key, "") {
		d.Rule = d.Unquoted()
	}
	why := d.Rule
	switch {
	case d.Key == "":
	case strings.HasPrefix(d.Rule, d.Key+" forbid "):
		why = d.Key + " forbids it"
	case strings.HasSuffix(d.Rule, ": no allow matches"):
		why = d.Key + " does not allow it"
	}
	if c.saved {
		why = "a key it acts with does not allow it"
	}
	out := Error{Error: a.calls(c) + " may not " + what + ": " + why + ".", Action: ask.do, On: ask.of.words, Rule: d.Rule, Side: sideAsker}
	if c.Turn != "" && ask.do != "startTurn" {
		out.Side = sideAgent
	}
	for i := len(c.Chain) - 1; i >= 0; i-- {
		out.Chain = append(out.Chain, c.Chain[i].Key)
	}
	return out
}

// calls is c by name, for a sentence: its agent's, or its key's. A text that is kept
// names neither.
func (a *API) calls(c *caller) string {
	if c.saved {
		return "This caller"
	}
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
func (a *API) recordRefusal(c *caller, ask question, d policy.Decision, tool string) {
	if a.cfg.Store == nil {
		return
	}
	r := a.refusalOf(c, ask, d)
	who, kind := c.Turn, ""
	if who == "" {
		who = c.KeyID
	}
	if ask.do == policy.Use {
		kind = "tool:" + ask.level.String()
	}
	a.refused.note(a.cfg.Now(), func(left int) error {
		return a.recordChanged(event.Event{Kind: event.ActionRefused, Action: r.Action, Resource: r.On, Rule: d.Rule, PolicySide: r.Side, PolicyChain: r.Chain, ToolName: tool, IntegrationKind: kind, Repeats: left, By: jobs.EventBy(c.actor())},
			"action.refused action=%s", ask.do)
	}, who, r.Action, r.On, d.Rule, tool, kind)
}

// lists says a tool on rt is in the list c sees: a route c's policy may
// call on some resource (askOf with no place known: every item of its
// type). Only discovery: the route decides each call.
func (c *caller) lists(rt *route) bool {
	of := object{}
	switch {
	case rt.at == atMachine:
		of = every(policy.Machine)
	case rt.res != "":
		of = every(rt.res)
	}
	return c.keeps(rt.asks(), of)
}

// limits are what a turn's request is held to beyond its key's lines: its
// place in its request tree, and where its edits land. None is an action a
// line could name: what the caller may do is policy.Decide's.
type limits interface {
	// ask checks a POST /api/v0/turns body, and gives the links of the job
	// it makes. ok false has answered.
	ask(a *API, w http.ResponseWriter, body *TurnRequest) (links queue.Links, ok bool)
	// hears is the session the replies go to when a POST /api/v0/ons body names
	// none, or "" when the grant has none of its own.
	hears() string
	// delivers says an on of c may start turns in session to. false has answered.
	delivers(a *API, w http.ResponseWriter, c *caller, to string) bool
	// machines is the machine reach of the grant, for what is a machine's
	// rather than a workspace's (its folders, its home): every machine, one
	// machine, or only the folders of its own workspace: none, for a turn in
	// scratch.
	machines(a *API) (machineReach, error)
	// makes checks a workspace the body asks for. ok false has answered.
	makes(a *API, w http.ResponseWriter, body *WorkspaceRequest) bool
	// home is the workspace a session opens in when the body names none, or
	// "" when the grant has none. ok false has answered.
	home(a *API, w http.ResponseWriter) (ids.WorkspaceID, bool)
}

// noLimits are the owner's own: none.
type noLimits struct{}

func (noLimits) ask(*API, http.ResponseWriter, *TurnRequest) (queue.Links, bool) {
	return queue.Links{}, true
}
func (noLimits) hears() string                                            { return "" }
func (noLimits) delivers(*API, http.ResponseWriter, *caller, string) bool { return true }
func (noLimits) machines(*API) (machineReach, error)                      { return machineReach{every: true}, nil }
func (noLimits) makes(*API, http.ResponseWriter, *WorkspaceRequest) bool {
	return true
}
func (noLimits) home(*API, http.ResponseWriter) (ids.WorkspaceID, bool) { return "", true }

// agentLimits are an agent turn's: the limits of tokens.go.
type agentLimits struct {
	a *API
	g run.Grant
}

func (l agentLimits) ask(a *API, w http.ResponseWriter, body *TurnRequest) (queue.Links, bool) {
	return a.askChecks(w, l.g, body)
}

// hears: an agent may watch any session its key lets it, and have the replies
// delivered to its own when the body names none.
func (l agentLimits) hears() string { return l.g.Session }

// delivers: a delivered reply starts a turn there, so the session is held as one a turn
// is sent to (toldRefusal), now and again at each delivery (sends). A turn in no folder
// is held to its own place besides (worksInSession). Registering it is free; each turn it
// delivers is work its turn asked for (queue/asked.go, deliverResult).
func (l agentLimits) delivers(a *API, w http.ResponseWriter, c *caller, to string) bool {
	in, err := a.worksInSession(l.g, to)
	if err == nil && !in {
		writeError(w, http.StatusForbidden, turnDeliverRefused)
		return false
	}
	why := ""
	if err == nil {
		why, err = a.toldRefusal(c, l.g, to)
	}
	switch {
	case err != nil:
		a.internal(w)
	case why != "":
		writeError(w, http.StatusForbidden, why)
	}
	return err == nil && why == ""
}

// machines: a turn that works in the folder as it is has every machine, as the
// person does. One in scratch has the folders of its own workspace only,
// so none, and never the machine's home.
func (l agentLimits) machines(a *API) (machineReach, error) {
	if l.g.InFolder {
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

// callerFor is the caller grant g makes, with its limits: none for an API key's,
// and an agent's for any other.
func (a *API) callerFor(g run.Grant) *caller {
	if g.KeyID != "" {
		return &caller{Grant: g, limits: noLimits{}, sight: a.newSight()}
	}
	return &caller{Grant: g, limits: agentLimits{a: a, g: g}, sight: a.newSight()}
}

// allow is the one door: it asks policy.Decide whether r's grant may do rt's
// action on the object r names (askOf), and says why not. The request it returns
// carries the caller, for the handler.
func (a *API) allow(w http.ResponseWriter, r *http.Request, rt *route, id string, g run.Grant) (*http.Request, bool) {
	c, step := r.Context().Value(stepKey{}).(*caller)
	if !step {
		c = a.callerFor(g)
	}
	// The session query's shape is checked for every grant: the resource
	// is read from it.
	if rt.at == atSessionQuery {
		if _, _, ok := sessionQuery(w, r); !ok {
			return nil, false
		}
	}
	ask, ok := a.askOf(w, r, rt, id, c)
	switch {
	case !ok:
		return nil, false
	case rt.always:
	case rt.in == inWorkspace:
		if !a.decideWorkspace(w, c, rt.op, ids.WorkspaceID(id), noWorkspace) {
			return nil, false
		}
	case !c.decideOr(a, w, ask, rt.missing(ask)):
		return nil, false
	}
	return r.WithContext(context.WithValue(r.Context(), callerKey{}, c)), true
}

// missing is what rt answers when the thing its path names is not there.
func (rt *route) missing(ask question) string {
	switch rt.at {
	case atTurn, atJob:
		return noTurn
	case atRun:
		return noRun
	}
	return notThere(ask)
}

// ofAsker are the reads of a turn that hold what that turn did and nothing of the
// session's others: what a turn may read of the turn that asked it. A call's context is
// none, since it holds the turns before.
var ofAsker = map[string]bool{"getTurn": true, "turnCalls": true, "turnTools": true, "turnRecord": true}

// askedBy says turn id of session is the turn that asked for c's own.
func (a *API) askedBy(c *caller, id, session string) (bool, error) {
	if c.Turn == "" || a.cfg.Queue == nil {
		return false, nil
	}
	j, err := a.cfg.Queue.JobByTurn(queue.DefaultTeam, c.Turn)
	if errors.Is(err, queue.ErrNotFound) {
		return false, nil
	}
	return err == nil && id == j.Links.AskedBy() && session == j.Links.AskedIn(), err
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

// askOf is what the door asks Decide for request r on rt: the object the path names (a session's {id}; a turn's session; a
// key's {id}, with its name; an agent's {id}, by its name; the session
// query), or every item of rt's type (policy.Every) for a list, a create or a
// route whose body names the item, whose handler then asks about the item
// itself; no object for a route on none. A workspace is asked by its sessions
// (decideWorkspace), not here. A turn the record and the queue do not hold is
// answered 404 here; ok is false once it has answered.
func (a *API) askOf(w http.ResponseWriter, r *http.Request, rt *route, id string, c *caller) (ask question, ok bool) {
	ask.do, c.at = rt.asks(), nil
	failed := func(err error) (question, bool) {
		if err == nil || errors.Is(err, queue.ErrNotFound) {
			writeError(w, http.StatusNotFound, noTurn)
		} else {
			a.internal(w)
		}
		return ask, false
	}
	in := func(session string) (question, bool) {
		ask.of = c.session(session)
		return ask, true
	}
	switch rt.at {
	case atSession:
		return in(id)
	case atTurn:
		asked := ""
		if q := r.URL.Query(); q.Has("session") {
			if vs := q["session"]; len(vs) != 1 {
				writeError(w, http.StatusForbidden, turnSessionTwice)
				return ask, false
			}
			asked = q.Get("session")
		}
		s, err := a.sessionOfTurn(id, asked)
		if err != nil || s == "" {
			return failed(err)
		}
		// The turn that asked for this one is this one's to read, with no line
		// that shares it. Its lines still decide.
		if ofAsker[rt.op] {
			switch asked, err := a.askedBy(c, id, s); {
			case err != nil:
				return failed(err)
			case asked:
				ask.of = c.ownSession(s)
				return ask, true
			}
		}
		return in(s)
	case atJob:
		if a.cfg.Queue == nil {
			writeError(w, http.StatusNotFound, noTurns)
			return ask, false
		}
		j, err := a.cfg.Queue.JobByTurn(queue.DefaultTeam, id)
		if err != nil {
			return failed(err)
		}
		return in(string(j.Spec.Session))
	case atWorkspace:
		return ask, true
	case atRun:
		of, err := a.startOfRun(id)
		if err != nil {
			a.internal(w)
			return ask, false
		}
		switch {
		case of != nil:
			ask.of = c.run(of)
		case policy.SeesAll(c.Chain):
			// No line names a run by its id: a root is asked as of every automation, and
			// the handler answers 404.
			ask.of = every(policy.Automation)
		default: // as one the caller does not see
			ask.of = absent(policy.Automation, id)
		}
		return ask, true
	case atMachine:
		// Of one by its id the handler asks again: one that its lines leave out is not there.
		ask.of = every(policy.Machine)
		return ask, true
	case atSessionQuery:
		if q := r.URL.Query(); q.Has("session") {
			return in(q.Get("session"))
		}
	}
	switch {
	case rt.res == "":
	case rt.fresh:
		ask.of = fresh(rt.res)
	case rt.in == inBody || rt.in == inItems, id == "" || !strings.Contains(rt.path, "{id}"), rt.res == policy.Model:
		// {id} of a route whose handler finds the session names an on, not a
		// session.
		ask.of = every(rt.res)
	case rt.res == policy.Agent:
		ask.of = c.agent(ids.AgentID(id))
	case rt.res == policy.Automation:
		// Its {id} is a name. One that was removed is not there, whatever was shared
		// of it.
		if ask.of = absent(rt.res, id); a.cfg.Store == nil {
			break
		}
		var err error
		if c.at, ask.of, err = a.automationCalled(c, id); err != nil {
			a.internal(w)
			return ask, false
		}
	case rt.res == policy.Machine:
		ask.of = c.machine(ids.MachineID(id))
	case rt.res == policy.KeyType:
		name := ""
		if !(policy.SeesAll(c.Chain) && policy.Everything(c.Chain)) {
			var err error
			if name, err = a.keyName(id); err != nil {
				a.internal(w)
				return ask, false
			}
		}
		ask.of = c.key(id, name)
	default:
		ask.of = open(rt.res, id, "")
	}
	return ask, true
}

// keyName is the name of key id when it is kept, a revoked one's too (GET
// /keys/{id}/made answers for one): a line names a key by either.
func (a *API) keyName(id string) (string, error) {
	if a.cfg.Keys == nil {
		return "", nil
	}
	name, err := a.cfg.Keys.KeyName(queue.DefaultTeam, id)
	if errors.Is(err, queue.ErrNotFound) {
		return "", nil
	}
	return name, err
}

// decideWorkspace asks policy.Decide whether c may do action on workspace ws:
// it holds its sessions' work (its changes, its applies), so each of them c sees is
// asked, and one that refuses refuses it. Every session that works in a folder as it is
// shares its workspace, whoever's it is: one c sees none of is not there for it, in the words missing. A
// workspace of no session is no typed object: only a line with no on matches it. One
// read of the record names them.
func (a *API) decideWorkspace(w http.ResponseWriter, c *caller, action string, ws ids.WorkspaceID, missing string) bool {
	sessions, err := a.cfg.Store.SessionsIn(ws)
	if err != nil {
		a.internal(w)
		return false
	}
	if len(sessions) == 0 {
		return c.decideIn(a, w, action, "")
	}
	seen, err := c.seenIn(sessions)
	if err != nil {
		a.internal(w)
		return false
	}
	if len(seen) == 0 {
		// As of one that is not there: the lines first, which know no session of it.
		return c.decideIn(a, w, action, "") && c.decideOr(a, w, question{do: action, of: c.session(sessions[0])}, missing)
	}
	for _, s := range seen {
		if !c.decideIn(a, w, action, s) {
			return false
		}
	}
	return true
}

// seenIn is those of sessions, the ones of a workspace, that c sees.
func (c *caller) seenIn(sessions []string) (seen []string, err error) {
	if err = c.know(sessions); err != nil {
		return nil, err
	}
	for _, s := range sessions {
		if c.sees(c.session(s)) {
			seen = append(seen, s)
		}
	}
	return seen, nil
}

// seesWorkspace says c sees the workspace of sessions: one of them, or that it has none.
func (c *caller) seesWorkspace(sessions []string) bool {
	seen, err := c.seenIn(sessions)
	return err == nil && (len(sessions) == 0 || len(seen) > 0)
}

// keepsWorkspace says a list or an event of a workspace of sessions is kept: as
// decideWorkspace decides one.
func (c *caller) keepsWorkspace(action string, sessions []string) bool {
	if len(sessions) == 0 {
		return c.keepsIn(action, "")
	}
	seen, err := c.seenIn(sessions)
	if err != nil {
		return false
	}
	for _, s := range seen {
		if !c.keepsIn(action, s) {
			return false
		}
	}
	return len(seen) > 0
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
