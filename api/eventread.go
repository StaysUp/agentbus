package api

// Who reads an event (DESIGN_policy.md, section 4). An event of a session is the
// session's, as everything in it is: a caller reads it when its policy lets it
// read that session's events. An event of no session is read by whoever may
// read what it holds: each kind names here the read that guards its contents,
// and the object. A kind that names none is served only to a caller that holds
// everything, so a new kind shows nothing until someone says who may read it
// (TestEveryKindSaysWhoReadsIt).
//
// Both routes that serve events as the record holds them ask here: the stream
// (GET /api/v0/events) and a session's page (GET /api/v0/sessions/{id}/events).
// Every other read of the record serves a view of its own, decided as that
// route's action.

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"regexp"
	"strings"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
)

// eventReader is one caller's reads of one request's events.
type eventReader struct {
	a *API
	c *caller
	// action is the route's own, asked of each event's session.
	action string
	// all: the caller is the root and holds everything, on every machine, so nothing is asked
	// per event.
	all bool
	// sessions are the answers for each session, asked once per request. A change of
	// the caller's policy applies to its next request.
	sessions map[string]bool
	// turns are the sessions of turns, and runs the automations of runs, found once
	// and never changed.
	turns map[string]string
	runs  map[string]*event.Automation // what the start of each says
	// ranOf are the automations of runs, by id, and ons who each on is of.
	ranOf map[string]ids.AutomationID
	ons   map[string]onOwner
	// inside are the sessions of workspaces, for a list that read them all at once, and
	// reach the folders the caller may be told of, once asked.
	inside map[string][]string
	reach  *machineReach
	// view is the machines there for the caller, once asked.
	view *machineView
	// in is the session of the event being told, "" for none.
	in string
	// sent are the fields shows changed, by their JSON names: a text or a list as it
	// is told, nil for one left out.
	sent map[string]any
}

// eventsFor is c's reads of the events a route serves; action is the route's.
func (a *API) eventsFor(c *caller, action string) *eventReader {
	return &eventReader{a: a, c: c, action: action, all: policy.SeesAll(c.Chain) && policy.Everything(c.Chain) && c.InFolder, sessions: map[string]bool{}, turns: map[string]string{}, runs: map[string]*event.Automation{}, ranOf: map[string]ids.AutomationID{}, ons: map[string]onOwner{}, sent: map[string]any{}}
}

// serves is the event data holds as the caller is sent it, ok false when it may
// not read it: as the record holds it, but for the ids of events (toldID), less a
// field its guard left out, less each by, who did it, that it may not read (hideBy),
// and its error as they may read it (reason). One that cannot be read is served to a
// caller that holds everything alone.
func (r *eventReader) serves(data []byte) (out []byte, ok bool) {
	clear(r.sent)
	if r.all {
		var of idsTold
		_ = json.Unmarshal(data, &of) // what it has of them, however little of it can be read
		r.tellIDs(of)
		return r.resend(data)
	}
	var of struct {
		Session    string     `json:"session"`
		JobSession string     `json:"job_session"`
		Kind       event.Kind `json:"kind"`
		idsTold
		keysTold
	}
	if json.Unmarshal(data, &of) != nil {
		return nil, false
	}
	r.tellIDs(of.idsTold)
	var e event.Event
	r.in = cmp.Or(of.Session, of.JobSession)
	if of.Session != "" && of.Kind != event.SessionCreated {
		// The session's, whole, but for who did it (hideBy) and the keys it names
		// (hideKeys): read only when it may say so.
		if !r.session(of.Session) {
			return nil, false
		}
		if !bytes.Contains(data, []byte(`"by":`)) && !r.mayNameMachine(data) && r.readsAll(of.keysTold) {
			return r.resend(data)
		}
		if json.Unmarshal(data, &e) != nil {
			return nil, false
		}
		r.hideBy(reflect.ValueOf(&e), "")
		r.hideKeys(&e)
		r.hideRemoved(&e)
		return r.resend(data)
	}
	if json.Unmarshal(data, &e) != nil {
		return nil, false
	}
	if e.Session != "" { // one that names the keys it belongs to
		if !r.session(e.Session) || !r.shows(&e, r.action) {
			return nil, false
		}
	} else if guard := eventGuards[e.Kind]; guard == nil || !guard(r, &e) {
		return nil, false
	}
	r.hideBy(reflect.ValueOf(&e), "")
	r.hideKeys(&e)
	if e.Error != "" && (e.On != nil || e.Automation != nil) {
		if text := r.reason(e.Error, r.keptOf(&e)); text != e.Error {
			r.sent["error"] = text
		}
	} else {
		r.hideRemoved(&e)
	}
	return r.resend(data)
}

// keysTold is who an event of a turn names beside its by: the key that asked for the turn,
// where the work came from, and who sent a message it was given.
type keysTold struct {
	KeyID  string        `json:"key_id"`
	Origin *event.Origin `json:"origin"`
	From   *event.Caller `json:"from"`
	Added  []struct {
		From *event.By `json:"from"`
	} `json:"added"`
}

func (r *eventReader) readsAll(k keysTold) bool {
	for _, a := range k.Added {
		if a.From != nil && (!r.tellsKey(a.From.KeyID) || r.hidesWork(a.From.Session, a.From.Turn, r.in)) {
			return false
		}
	}
	return r.tellsKey(k.KeyID) && (k.From == nil || r.tellsKey(k.From.KeyID)) &&
		r.originTold(k.Origin, r.in) == k.Origin && r.callerTold(k.From, r.in) == k.From
}

// tellsKey says the caller may be told of key id, its own too, or that there is none.
func (r *eventReader) tellsKey(id string) bool { return id == "" || r.names("key", id, "") }

// hideKeys takes out of e each key of keysTold the caller may not read: its id, its name
// and its sign-in, and the work an added message came from. That a person asked stays.
func (r *eventReader) hideKeys(e *event.Event) {
	leave := func(paths ...string) {
		for _, p := range paths {
			r.sent[p] = nil
		}
	}
	if !r.tellsKey(e.KeyID) {
		leave("key_id", "key_name", "signin")
	}
	if e.From != nil && !r.tellsKey(e.From.KeyID) {
		leave("from.key_id", "from.key_name") // a person's, so nothing else of from is left out
	}
	if _, cut := r.sent["origin"]; cut && e.IdempotencyKey != "" {
		leave("idempotency_key") // AgentBus makes it of the ids in origin
	}
	for i := range e.Added {
		if by := e.Added[i].From; by != nil && r.hidesWork(by.Session, by.Turn, r.in) {
			by.Session, by.Turn = "", ""
			if by.Agent != "" && !r.agent(by.Agent) {
				by.Agent = ""
			}
			r.sent["added"] = e.Added
		}
		if by := e.Added[i].From; by != nil && !r.tellsKey(by.KeyID) {
			by.KeyID, by.KeyName, by.SignIn = "", "", ""
			r.sent["added"] = e.Added
		}
	}
}

// resend is data with the fields r.sent names told as it says.
func (r *eventReader) resend(data []byte) ([]byte, bool) {
	for path, told := range r.sent {
		var err error
		if data, err = resent(data, path, told); err != nil {
			return nil, false
		}
	}
	return data, true
}

// resent is the JSON object data with text in place of the field at path, its names
// joined with dots, or without that field for nil.
func resent(data []byte, path string, told any) ([]byte, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	name, below, deep := strings.Cut(path, ".")
	var err error
	if deep {
		fields[name], err = resent(fields[name], below, told)
	} else if delete(fields, name); told != nil {
		fields[name], err = json.Marshal(told)
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(fields)
}

// keptOf is what decides who reads the error of e, an event of an on or an
// automation. A key that cannot be read now is none.
func (r *eventReader) keptOf(e *event.Event) kept {
	if e.On != nil {
		of, _ := r.onOwner(e.On.ID)
		return kept{of: e.ErrorOf, key: of.key, automation: of.automation}
	}
	of, id := e.Automation, runStartedID(e.Automation.Run)
	if of.Run == "" {
		id = automationAddedID(of.ID)
	}
	k := kept{of: e.ErrorOf, automation: of.ID}
	if evs, err := r.a.cfg.Store.EventsByID(id); err == nil && len(evs) > 0 {
		k.key = evs[0].Automation.KeyID
	}
	return k
}

// eventGuard says whether r's caller may read what e, an event of no session,
// holds, and takes out of e what is left out for it (shows).
type eventGuard func(r *eventReader, e *event.Event) bool

// eventGuards is every kind's. The action named is the one that reads the same
// facts on the API.
var eventGuards = map[event.Kind]eventGuard{
	// A key's own policy, its name and its version.
	event.KeyCreated:        byKey,
	event.KeyUpdated:        byKey,
	event.KeyRevoked:        byKey,
	event.KeySecretReplaced: byKey,
	event.SignInCreated:     byKey,
	event.SignInEnded:       byKey,
	// It quotes a line of a key's policy and names the keys above the one that
	// asked, so it is read as those keys are (chain); and it names an object, so that
	// one's own read is asked too. No route lists refusals: GET /keys/{id} is
	// where the line it quotes is read.
	event.ActionRefused: func(r *eventReader, e *event.Event) bool {
		if e.By != nil && e.By.KeyID != "" && !r.key(e.By.KeyID) {
			return false
		}
		return r.chain(e) && r.object(e.Resource)
	},
	// Who made the code reads of it. One made with no key is a sign-in of the root's.
	event.SignInCodeMade: func(r *eventReader, e *event.Event) bool {
		return r.may("listKeys", every(policy.KeyType)) && (policy.SeesAll(r.c.Chain) || e.By != nil && r.readsBy(e.By))
	},

	event.SettingsChanged: func(r *eventReader, e *event.Event) bool {
		switch e.Setting {
		case settings.SettingPermissions:
			return r.may("getSettings", object{})
		case settings.SettingAgents:
			for _, k := range e.Keys {
				id, _, _ := strings.Cut(k, ".")
				if !r.agent(ids.AgentID(id)) {
					return false
				}
			}
			return len(e.Keys) > 0
		}
		return r.may("getSettings", object{})
	},
	event.SecretSet:     asks("listSecrets", object{}),
	event.SecretRemoved: asks("listSecrets", object{}),
	// Through an integration with no turn: the read of its tools, a key's call.
	event.IntegrationAdded:     byIntegration,
	event.IntegrationRemoved:   byIntegration,
	event.IntegrationRequested: byIntegration,
	event.IntegrationCompleted: byIntegration,
	// Its tools were read, so its secret was set then.
	event.IntegrationToolUnoffered: func(r *eventReader, _ *event.Event) bool {
		return r.may("getIntegration", object{}) && r.may("listSecrets", object{})
	},

	// It names the key the machine was born with, left out as any key is.
	event.RunnerEnrolled: func(r *eventReader, e *event.Event) bool {
		return byMachine(r, e) && r.shows(e, "getTurn")
	},
	event.RunnerGone:         byMachine,
	event.RunnerBack:         byMachine,
	event.RunnerAsked:        byMachine,
	event.RunnerDeclined:     byMachine,
	event.RunnerReported:     byMachine,
	event.RunnerRemoved:      byMachine,
	event.RunnerLabelSet:     byMachine, // as the machine's row does
	event.RunnerLabelRemoved: byMachine,
	event.FolderRegistered: func(r *eventReader, e *event.Event) bool {
		reach, err := r.c.limits.machines(r.a)
		return err == nil && r.may("listFolders", object{}) && r.may("listFolders", r.c.readMachine(ids.MachineID(e.Machine))) && reach.folder(e.Machine, e.FolderRef)
	},
	event.PlanUsage: func(r *eventReader, e *event.Event) bool {
		if e.Plan != nil && e.Plan.Runner != "" {
			if view, err := r.a.machinesFor(r.c, "listRunners"); err != nil || !view.tells(e.Plan.Runner) {
				return false
			}
		}
		return r.may("listPlanUsage", object{})
	},
	event.SubscriptionConnected: asks("listSubscriptions", object{}),
	event.SubscriptionFailed:    asks("listSubscriptions", object{}),

	// Facts of a turn, an on or a command, which carry no session so that what
	// waits on them reads them: job_session, or who asked, names theirs.
	event.TurnAsked:    byTurn,
	event.TurnTaken:    byTurn,
	event.TurnEnded:    byTurn,
	event.OnRegistered: byOn,
	event.OnRemoved:    byOn,
	event.OnSkipped:    byOn,
	// A run's events hold its steps' results, as GET of the run does: whoever
	// may read the run reads them.
	event.AutomationAdded:        byAutomation("getAutomation"),
	event.AutomationRemoved:      byAutomation("getAutomation"),
	event.AutomationRunStarted:   byAutomation("getRun"),
	event.AutomationStepStarted:  byAutomation("getRun"),
	event.AutomationStepEnded:    byAutomation("getRun"),
	event.AutomationRunEnded:     byAutomation("getRun"),
	event.AutomationRunDelivered: byAutomation("getRun"),
	event.CommandEnded: func(r *eventReader, e *event.Event) bool {
		return e.Origin != nil && e.Origin.Session != "" && r.c.keepsIn("getCommand", e.Origin.Session)
	},
	// A drop holds one count and the sessions it may have been of, so it is
	// read by a caller that may read every one of them.
	event.EventsDropped: func(r *eventReader, e *event.Event) bool {
		if e.AllSessions || len(e.Sessions) == 0 {
			return r.session("")
		}
		for _, s := range e.Sessions {
			if !r.session(s) {
				return false
			}
		}
		return true
	},

	// Facts of a workspace: every session's work in it.
	event.WorkspaceCreated:   byWorkspace("getWorkspace"),
	event.WorkspaceClosed:    byWorkspace("getWorkspace"),
	event.WorkspaceFailed:    byWorkspace("getWorkspace"),
	event.WorkspaceKept:      byWorkspace("getWorkspace"),
	event.WorkspaceApplied:   byWorkspace("workspaceChanges"),
	event.WorkspaceDiscarded: byWorkspace("workspaceChanges"),
	event.WorkspaceUpdated:   byWorkspace("workspaceChanges"),
	event.WorkspaceSnapshot:  byWorkspace("workspaceChanges"),
	event.ChangesPreviewed:   byWorkspace("workspaceChanges"),
	event.FilesRemoved: func(r *eventReader, e *event.Event) bool {
		if e.Removed != nil && e.Removed.Agent != "" {
			return r.agent(e.Removed.Agent)
		}
		return e.Workspace != "" && r.workspace("getWorkspace", e.Workspace)
	},

	// These are always of a session. One that names none is of no session
	// anyone can be asked about.
	event.TurnStarted:          ofASession,
	event.ModelRequested:       ofASession,
	event.ModelResponded:       ofASession,
	event.ToolRequested:        ofASession,
	event.ToolCompleted:        ofASession,
	event.TurnCompleted:        ofASession,
	event.SessionRegistered:    ofASession,
	event.RunStarted:           ofASession,
	event.RunEnded:             ofASession,
	event.SchemaUnexpected:     ofASession,
	event.ReplayFailed:         ofASession,
	event.HistoryShortened:     ofASession,
	event.HistoryCompacted:     ofASession,
	event.HistoryMissing:       ofASession,
	event.NoteHeld:             ofASession,
	event.ToolRefused:          ofASession,
	event.ToolOutside:          ofASession,
	event.ApprovalRequested:    ofASession,
	event.ApprovalDecided:      ofASession,
	event.ToolsListed:          ofASession,
	event.ToolServed:           ofASession,
	event.ContextAdded:         ofASession,
	event.NetworkRefused:       ofASession,
	event.CallRefused:          ofASession,
	event.VendorCalled:         ofASession,
	event.CommandQueued:        ofASession,
	event.CommandStarted:       ofASession,
	event.CommandRan:           ofASession,
	event.CommandFailed:        ofASession,
	event.TurnChanged:          ofASession,
	event.TurnApplied:          ofASession,
	event.RecordLeftOut:        ofASession,
	event.WallRefused:          ofASession,
	event.DeliveryRefused:      ofASession,
	event.SessionCreated:       ofASession,
	event.SessionRenamed:       ofASession,
	event.SessionStatusChanged: ofASession,
	event.SessionAgent:         ofASession,
	event.SessionArchived:      ofASession,
}

func ofASession(*eventReader, *event.Event) bool { return false }

// asks is a kind whose contents one read guards, on the object of.
func asks(action string, of object) eventGuard {
	return func(r *eventReader, _ *event.Event) bool { return r.may(action, of) }
}

// byMachine asks as GET /api/v0/runners does of the machine.
func byMachine(r *eventReader, e *event.Event) bool {
	return r.may("listRunners", r.c.readMachine(ids.MachineID(e.Runner)))
}

func byKey(r *eventReader, e *event.Event) bool { return r.key(e.KeyID) }

// byIntegration asks for the version of a secret too, which the integration
// itself shows only to a caller that may list secrets (viewOf).
func byIntegration(r *eventReader, e *event.Event) bool {
	return r.may("getIntegration", object{}) && (e.SecretVersion == "" || r.may("listSecrets", object{}))
}

func byTurn(r *eventReader, e *event.Event) bool {
	session := e.JobSession
	if session == "" { // an older record's
		var err error
		if session, err = r.a.sessionOfTurn(e.Turn, ""); err != nil {
			return false
		}
	}
	return session != "" && r.c.keepsIn("getTurn", session)
}

// byOn asks as GET /api/v0/ons does.
func byOn(r *eventReader, e *event.Event) bool {
	if e.On == nil {
		return false
	}
	if r.all {
		return true
	}
	var of onOwner
	if e.On.Automation != "" || e.JobSession == "" {
		var err error
		if of, err = r.onOwner(e.On.ID); err != nil || e.On.Automation != "" && of.automation == "" {
			return false // nothing says whose it is
		}
	}
	return r.on(e.JobSession, of.key, of.automation) && r.shows(e, "listOns")
}

// on says the caller is told of an on that delivers to session: the session's, and, for
// one that starts an automation, by its id, whoever reads that; one that names neither is
// its key's.
func (r *eventReader) on(session, key string, automation ids.AutomationID) bool {
	of := r.c.session(session)
	if session == "" {
		of = r.c.ofKey(key, automation != "")
	}
	return r.may("listOns", of) && (automation == "" || r.c.readsAdded(automation))
}

// onOwner is the key an on asks with and the id of the automation it starts, which are
// set once.
type onOwner struct {
	key        string
	automation ids.AutomationID
}

func (r *eventReader) onOwner(id string) (onOwner, error) {
	if of, ok := r.ons[id]; ok {
		return of, nil
	}
	key, automation, err := r.a.cfg.Queue.OnOwner(queue.DefaultTeam, id)
	if err != nil {
		return onOwner{}, err
	}
	of := onOwner{key, automation}
	if of != (onOwner{}) {
		r.ons[id] = of
	}
	return of, nil
}

// ran says the caller reads the automation run was of.
func (r *eventReader) ran(run string) bool {
	id := r.ranBy(run)
	return id != "" && r.c.readsAdded(id)
}

// ranBy is the automation run was of, "" when that is not known.
func (r *eventReader) ranBy(run string) ids.AutomationID {
	if id := r.ranOf[run]; id != "" {
		return id
	}
	if of := r.start(run); of != nil {
		return of.ID
	}
	return ""
}

func byAutomation(action string) eventGuard {
	return func(r *eventReader, e *event.Event) bool {
		if e.Automation == nil {
			return false
		}
		of := r.c.automation(e.Automation)
		if e.Automation.Run != "" {
			// Only a run's start names the key the run acts with.
			start := e.Automation
			if e.Kind != event.AutomationRunStarted {
				start = r.start(start.Run)
			}
			if of = absent(policy.Automation, e.Automation.Name); start != nil {
				of = r.c.run(start)
			}
		}
		return r.may(action, of) && r.shows(e, "getTurn")
	}
}

// found is of(id), kept in at once it is known; "" for a thing that is not there.
func found(at map[string]string, id string, of func(string) (string, error)) string {
	v, ok := at[id]
	if !ok {
		var err error
		if v, err = of(id); err == nil && v != "" {
			at[id] = v
		}
	}
	return v
}

// run says the caller reads run id.
func (r *eventReader) run(id string) bool {
	of := r.start(id)
	return of != nil && r.may("getRun", r.c.run(of))
}

// start is what the start of run says of it, nil for one that is not there.
func (r *eventReader) start(run string) *event.Automation {
	if of := r.runs[run]; of != nil {
		return of
	}
	of, err := r.a.startOfRun(run)
	if err != nil || of == nil {
		return nil
	}
	r.runs[run] = of
	return of
}

// sessionOf is the session of turn id, "" for one that is not there.
func (r *eventReader) sessionOf(id string) string {
	return found(r.turns, id, func(id string) (string, error) { return r.a.sessionOfTurn(id, "") })
}

// turn says the caller may do action in the session of turn id.
func (r *eventReader) turn(action, id string) bool {
	session := r.sessionOf(id)
	return session != "" && r.c.keepsIn(action, session)
}

// automation says the caller may be told this name of an automation, there or not.
func (r *eventReader) automation(name string) bool {
	return r.c.readsAutomationName(name, false)
}

// seenBy is c's reads for an answer that names things c did not: agents, sessions,
// automations. The rule of each: what c may not read is answered as what is not
// there, in the same words.
func (a *API) seenBy(c *caller) *eventReader { return a.eventsFor(c, "getSession") }

// agentNamed is the saved agent name names, by its name or its id; seen is false
// when there is none, and alike when the caller may not read it.
func (r *eventReader) agentNamed(name string) (id ids.AgentID, seen bool) {
	id, why := r.a.agentOf(r.c, ids.AgentText(name))
	if why != "" {
		return "", false
	}
	if _, err := r.a.resolveAgent(r.c, id); err != nil {
		return "", false
	}
	return id, r.agent(id)
}

// automationNamed is the automation of that name, alike.
func (r *eventReader) automationNamed(name string) (automation, bool, error) {
	m, of, err := r.a.automationCalled(r.c, name)
	if err != nil || m == nil || !r.may("getAutomation", of) {
		return automation{}, false, err
	}
	return *m, true, nil
}

func byWorkspace(action string) eventGuard {
	return func(r *eventReader, e *event.Event) bool {
		return e.Workspace != "" && r.workspace(action, e.Workspace)
	}
}

func (r *eventReader) may(action string, of object) bool { return r.c.keeps(action, of) }

// session says the caller reads the events of session, or of none in particular
// for "".
func (r *eventReader) session(session string) bool {
	keep, ok := r.sessions[session]
	if !ok {
		keep = r.c.keepsIn(r.action, session)
		r.sessions[session] = keep
	}
	return keep
}

// key says the caller reads key id.
func (r *eventReader) key(id string) bool { return r.c.readsKey(id) }

// chain says the caller reads the refusal e: the key that was refused, the first of its
// chain, and each key above that, but for those it does not see. Of these it is told the
// id, as on the row of its own key, and not the line.
func (r *eventReader) chain(e *event.Event) bool {
	if len(e.PolicyChain) == 0 {
		return r.may("listKeys", every(policy.KeyType))
	}
	for i, id := range e.PolicyChain {
		if !strings.HasPrefix(id, "key_") || r.key(id) {
			continue // any other link is no key: a mode's, in a record from 0.7.3
		}
		if i == 0 || r.c.sees(r.c.key(id)) {
			return false
		}
		if rule := policy.Unquoted(e.Rule, id); rule != e.Rule {
			r.sent["rule"] = rule
		}
	}
	return true
}

// agent says the caller reads agent id, a removed one by the name it had. One
// that has none, such as a command, is named by its id.
func (r *eventReader) agent(id ids.AgentID) bool {
	return r.a.cfg.Agents != nil && r.may("getAgent", r.c.agent(id))
}

// workspace says the caller may do action in every session of ws it sees
// (decideWorkspace).
func (r *eventReader) workspace(action, ws string) bool {
	in, err := r.a.cfg.Store.SessionsIn(ids.WorkspaceID(ws))
	if err != nil {
		return false
	}
	return r.c.keepsWorkspace(action, in)
}

// object says the caller reads the object a refusal names, by its type; one that
// stands for a whole type, or is of none, names nothing. One of a type a key makes that
// is not asked about here is told to nobody.
func (r *eventReader) object(on string) bool {
	typ, name, _ := strings.Cut(on, "::")
	if name == "" || name == "*" {
		return true
	}
	switch typ {
	case policy.Session:
		return r.session(name)
	case policy.Agent:
		return r.c.readsAgentName(name, true)
	case policy.Automation:
		return r.c.readsAutomationName(name, true)
	case policy.Integration:
		return r.may("getIntegration", object{}) // as its route asks
	case policy.Machine:
		return r.machine(name)
	case policy.KeyType:
		if strings.HasPrefix(name, "key_") {
			return r.key(name)
		}
		// A name is of a key that was refused to be made: whoever reads who asked is told
		// it, but for a line of their own on that name.
		return r.c.decideNamed(question{do: "getKey", of: absent(typ, name)}).Allow
	}
	return !policy.Held(on)
}

// opaque are the shapes of an event's id that is made of no other thing's: a random one,
// and the gateway's, its own run and a number.
var opaque = regexp.MustCompile(`^(evt_[0-9a-f]{16}|e-[0-9a-f]{8}-[0-9]+)$`)

// toldID is id, an event's, as every reader is told it, the root too: its hash, unless it is
// of a shape made of no other thing (opaque). So it gives away no id, asks nothing of the
// reader, and is the same for all of them, at all times and wherever an event names
// another. The record keeps the id as it was made: what writes an event once finds it by that.
func toldID(id string) string {
	if id == "" || opaque.MatchString(id) {
		return id
	}
	sum := sha256.Sum256([]byte(id))
	return "evt_" + hex.EncodeToString(sum[:8])
}

// idsTold is every field of an event that holds an event's id (names:"event").
type idsTold struct {
	ID      string  `json:"id"`
	Removed eventOf `json:"removed"`
	PutAway eventOf `json:"put_away"`
	LeftOut eventOf `json:"left_out"`
}

type eventOf struct {
	Event string `json:"event"`
}

// tellIDs has each event's id of an event told as toldID says.
func (r *eventReader) tellIDs(of idsTold) {
	for at, id := range map[string]string{"id": of.ID, "removed.event": of.Removed.Event, "put_away.event": of.PutAway.Event, "left_out.event": of.LeftOut.Event} {
		if told := toldID(id); told != id {
			r.sent[at] = told
		}
	}
}
