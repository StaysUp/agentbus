package api

// POST /api/v0/turns names its agent and its folder by name as well as by id
// (0.7.1). A name is read from the record only: an agent's from the saved
// agents, a folder's and a machine's from the machines' reports on the queue
// (GET /api/v0/runners, GET /api/v0/folders). Control never reads a folder,
// and nothing here waits for a runner: a folder no report lists is not
// found, whatever its machine holds.

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/store"
)

// Bounds of the names a turn may send, so a refusal that quotes one stays
// short: an agent's name (agents.MaxName), a folder's last path part, and a
// machine's name.
const (
	maxNamedFolder  = 255
	maxNamedMachine = 255
)

// Refusals of a turn that names its folder. Fixed wording; a name the caller
// sent is quoted (strconv.Quote) only once its length is bounded.
const (
	turnFolderAndSession = "send session, or folder or folder_ref with agent, not both"
	turnFolderBoth       = "send folder or folder_ref, not both"
	turnFolderNoAgent    = "a turn that names its folder needs agent: its mode picks the workspace"
	turnNoAgent          = "a first turn needs agent: send agent and prompt to start a session, or session to continue one"
	turnReportAlone      = "report is for a first turn, which opens its session: a session reports as it was opened to, and POST /api/v0/ons adds another report"
	turnOnAlone          = "on goes with folder or folder_ref"
	badTurnFolder        = "folder must be a folder's name as GET /api/v0/folders lists it, 1 to 255 bytes with no / in it; a path goes to POST /api/v0/sessions"
	badTurnOn            = "on must be a machine's name or id as GET /api/v0/runners lists it, 1 to 255 bytes"
	badAgentName         = "agent must be a saved agent's id or name, at most 100 bytes; GET /api/v0/agents lists them"
)

// namedAgentID is the id of the saved agent v names on POST /api/v0/turns.
// An id is used as it is, so ids keep working: an id always wins over another
// agent's name, and a removed agent's id stays that id (resolveAgent then
// says it was removed), never another agent's name. Else v is a saved
// agent's name, ignoring case. A value that names neither and has no id's
// shape is refused here, in the turn's own words (msg); one of an id's shape
// goes on to resolveAgent, which says it is not a saved agent, as for every
// route that takes an agent's id.
func (a *API) namedAgentID(v ids.AgentID) (id ids.AgentID, msg string) {
	if v == "" || a.cfg.Agents == nil {
		return v, ""
	}
	if len(v) > agents.MaxName {
		return v, badAgentName
	}
	if _, err := a.cfg.Agents.Resolve(v); err == nil || errors.Is(err, agents.ErrRemoved) {
		return v, ""
	}
	if ag, ok := a.cfg.Agents.Named(string(v)); ok {
		return ag.ID, ""
	}
	if !sessionID.MatchString(string(v)) {
		return v, "agent " + strconv.Quote(string(v)) + " is not a saved agent's id or name; GET /api/v0/agents lists them"
	}
	return v, ""
}

// firstTurn serves POST /api/v0/turns for a turn that names no session: it
// opens the session as POST /api/v0/sessions would, and queues its first turn,
// in one write. With a folder (folder by name, or folder_ref) the agent's mode
// picks the workspace. With none, a turn token's session opens where the asking
// turn works, or, for an agent that may do less, in a workspace of its own
// (askedWorkspace); an API key's runs in a scratch of its own (planScratch).
//
// A key that already made a turn got that turn before this (run: the
// queue's own key lookup, queue.TurnOfKey, on what the request sent), so
// nothing read here (the folder, the agent, its mode) can refuse a retry.
//
// Nothing is made unless the turn is queued. Every check is a read and runs
// first: the body, the agent, the folder, the session's plan (openSession
// with a plan writes nothing), the turn token's tree rule, the shell checks.
// Then one job write (queue.CreateOpeningTurn) checks the queue's refusals
// (the key, a removed machine, a revoked key, a full queue) and
// only then, in its transaction, writes the opener's on and the plan
// (recordPlan): the workspace, the session with its key turn/<scoped key>
// (k.Scoped(), in a namespace no caller can send, as idempotencyKey excludes
// '/'), and its
// agent. A retry with the same key plans the same session and the queue
// answers with the job the key made.
func (a *API) firstTurn(w http.ResponseWriter, r *http.Request, body *TurnRequest, k queue.Asked) {
	named := body.Folder != "" || body.FolderRef != ""
	switch {
	case body.Session != "":
		writeError(w, http.StatusBadRequest, turnFolderAndSession)
		return
	case body.Folder != "" && body.FolderRef != "":
		writeError(w, http.StatusBadRequest, turnFolderBoth)
		return
	case body.Agent == "" && !named:
		writeError(w, http.StatusBadRequest, turnNoAgent)
		return
	case body.Agent == "":
		writeError(w, http.StatusBadRequest, turnFolderNoAgent)
		return
	case body.FolderRef != "" && !queue.FolderRefShape.MatchString(body.FolderRef):
		writeError(w, http.StatusBadRequest, "folder_ref must be "+queue.FolderRefShape.String())
		return
	case body.Folder != "" && (len(body.Folder) > maxNamedFolder || strings.ContainsAny(body.Folder, "/\x00") || !utf8.ValidString(body.Folder)):
		writeError(w, http.StatusBadRequest, badTurnFolder)
		return
	case len(body.On) > maxNamedMachine || !utf8.ValidString(body.On):
		writeError(w, http.StatusBadRequest, badTurnOn)
		return
	}
	if msg := run.CheckPrompt(body.Prompt, body.Model); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if msg := checkReport(body.Report); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if m := body.TimeoutMinutes; m != 0 && (m < 1 || m > MaxCommandMinutes) {
		writeError(w, http.StatusBadRequest, commandBadTimeout)
		return
	}
	var msg string
	if body.Agent, msg = a.namedAgentID(body.Agent); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	// Who asks: a turn token's turn asks for work in its tree (askedLinks).
	who := callerOf(r)
	var links queue.Links
	asker, asked := who.limits.(agentLimits)
	if asked {
		links = askedLinks(asker.g)
	}
	links.KeyID, links.KeyName = who.KeyID, who.KeyName
	ag, ok := a.turnAgent(w, body.Agent, k)
	if !ok {
		return
	}
	// The agent is decided here, before the session is made.
	if !who.decideTurn(a, w, "", ag) {
		return
	}
	// A turn that opens a session where it works needs what POST
	// /api/v0/sessions asks of its key. One that names a folder has needed
	// startTurn alone since 0.7.1, and goes on so.
	if asked && !named && !who.decide(a, w, "createSession", policy.New(policy.Session)) {
		return
	}
	req := SessionRequest{Agent: body.Agent, Report: body.Report}
	if k.Key != "" {
		req.IdempotencyKey = "turn/" + k.Scoped()
	}
	plan := &sessionPlan{}
	opened := func(s CreateSessionResponse) { body.Session = s.Session }
	switch {
	case named:
		ref, machine, status, msg, err := a.namedFolder(r, body.Folder, body.FolderRef, body.On)
		if err != nil {
			a.internal(w)
			return
		}
		if msg != "" {
			writeError(w, status, msg)
			return
		}
		req.FolderRef, req.Machine = ref, machine
		a.openSession(w, r, req, plan, opened)
	case asked:
		a.openSession(w, r, req, plan, opened)
	default:
		a.planScratch(w, who, req, ag, plan, opened)
	}
	if body.Session == "" {
		return
	}
	wsp := plan.workspace
	// A turn token's tree rule (askChecks), read on the plan: its own
	// session opens this one, so only the mode is left to hold it to.
	if asked && !withinMode(asker.g, wsp) {
		writeError(w, http.StatusForbidden, turnBranchRefused)
		return
	}
	timeLimit := int64(body.TimeoutMinutes) * 60
	h, isH := harness.Get(ag.Harness)
	shell := isH && h.Info().NoModel
	if shell {
		if timeLimit, ok = a.shellTurn(w, who, body, k); !ok {
			return
		}
	}
	if !a.mayAskUnboxed(w, who, plan.scratch, ag) {
		return
	}
	spec := queue.Spec{Prompt: body.Prompt, Model: body.Model, Session: ids.SessionID(body.Session)}
	placeOn(&spec, wsp, plan.scratch)
	// The agent's mode is checked by the job write (queue.ModeRefusal), after
	// its key lookup: a retry of a key that made a turn gets that turn, even
	// once the agent's mode has changed, and a new turn is held to it there.
	a.withAgent(&spec, ag)
	spec.TimeLimit = timeLimit
	if spec.Model == "" {
		spec.AgentModel = ag.Model
	}
	job, created, err := a.cfg.Queue.CreateOpeningTurn(queue.DefaultTeam, k, spec, links,
		queue.Opening{Ons: plan.ons, Record: func() error {
			if err := a.recordPlan(plan); err != nil || a.afterRecord == nil {
				return err
			}
			return a.afterRecord()
		}})
	a.answerQueued(w, r, job, created, err)
}

// sessionPlan is the session a one-call first turn opens, planned and not
// yet written (openSession with a plan): what recordPlan writes in the turn's
// job write, and only there.
type sessionPlan struct {
	// workspace is the workspace the turn runs in, as planned: read from the
	// record when it is there, else as wsEvent will make it.
	workspace store.Workspace
	// scratch, for a session with no folder, is the session whose scratch it
	// runs in, and workspace is then no workspace but that place (scratchPlace).
	scratch ids.SessionID
	// wsEvent is the workspace.created to write, when the workspace is new.
	wsEvent *event.Event
	// created is the session.created to write, with its key and hash; nil
	// when the key already made the session.
	created *event.Event
	// session is the session's id; agent and harness its agent, to bind.
	session string
	agent   ids.AgentID
	harness string
	// ons are the ons over the session, written in the job's transaction.
	ons []queue.WatchOnRequest
}

// planWorkspace takes e, a workspace.created, as the plan's new workspace, as
// store.Workspace will read it.
func (p *sessionPlan) planWorkspace(e event.Event) {
	p.wsEvent = &e
	sb := e.Sandbox != nil && *e.Sandbox
	mode := e.Mode
	if mode == "" && !sb {
		mode = store.ModeDirect
	}
	p.workspace = store.Workspace{ID: e.Workspace, Folder: e.Folder, FolderRef: e.FolderRef, Machine: e.Machine, Sandbox: sb, Mode: mode, Created: e.Time, Asked: e.Asked}
	for _, f := range e.Folders {
		p.workspace.Folders = append(p.workspace.Folders, store.WorkspaceFolder{Name: ids.FolderName(f.Name), Folder: f.Folder, FolderRef: f.FolderRef})
	}
	if len(e.Folders) == 0 {
		p.workspace.Folders = []store.WorkspaceFolder{{Folder: e.Folder, FolderRef: e.FolderRef}}
	}
}

// planSession is openSession's last step with a plan: the session its key
// already made (its earlier write was kept though its job was not: the
// fault CreateOpeningTurn names), or the one resolve makes, put in plan with
// its agent and its opener's on, and handed to done. Nothing is written.
func (a *API) planSession(w http.ResponseWriter, c *caller, body SessionRequest, own *agents.Agent, asker *event.Origin, hash, id string, plan *sessionPlan,
	resolve func() (event.Event, bool), done func(CreateSessionResponse)) {
	sID := ""
	if body.IdempotencyKey != "" {
		made, hitHash, found, err := a.cfg.Store.CreatedByKey(event.SessionCreated, "$.session", body.IdempotencyKey)
		if err != nil {
			a.internal(w)
			return
		}
		if found && hitHash != hash {
			writeError(w, http.StatusConflict, sessionConflict)
			return
		}
		if found {
			sID = made
			wsID, found, err := a.cfg.Store.WorkspaceOf(ids.SessionID(made))
			if err == nil && found {
				plan.workspace, plan.scratch, _, _, found, err = a.place(wsID)
			}
			if err != nil || !found {
				a.internal(w)
				return
			}
		}
	}
	if sID == "" {
		e, ok := resolve()
		if !ok {
			return
		}
		e.IdempotencyKey, e.RequestHash = body.IdempotencyKey, hash
		plan.created, sID = &e, id
	}
	plan.session = sID
	if body.Agent != "" {
		plan.agent, plan.harness = body.Agent, own.Harness
	}
	if asker != nil && body.Report != ReportNone {
		plan.ons = append(plan.ons, a.reportBackOn(sID, body.Report, "session/"+sID, c, asker))
	}
	done(CreateSessionResponse{Session: sID, Workspace: plan.workspace.ID})
}

// recordPlan writes plan to control's record: called by the turn's job write
// in its transaction (queue.Opening.Record), so it never calls the queue.
// Each write is idempotent, so a retry after a write whose job was not kept
// writes nothing twice.
func (a *API) recordPlan(p *sessionPlan) error {
	if p.wsEvent != nil {
		if _, err := a.cfg.Store.AppendOnce(*p.wsEvent); err != nil {
			return err
		}
	}
	if p.created != nil {
		made, _, _, err := a.cfg.Store.AppendForKey(*p.created, "$.session")
		if err != nil {
			return err
		}
		if made != "" && made != p.session {
			return errPlanTaken
		}
	}
	if p.agent != "" {
		bound, err := a.cfg.Store.SetSessionAgent(ids.SessionID(p.session), p.agent, p.harness, a.cfg.Now())
		if err != nil {
			return err
		}
		if bound != p.agent {
			return errPlanTaken
		}
	}
	return nil
}

// turnFingerprint names a turn request by every field the caller sent, as
// sent: each by its name, with its value quoted, so no value runs into the
// next. The idempotency key is the one field left out, as it is what the
// fingerprint is kept under. Built field by field, never by a struct's
// encoding, so no tag can drop a field from it; a test walks TurnRequest's
// fields so a new one cannot be forgotten (TestTurnFingerprintTakesEveryField).
//
// A field newer than 0.7.5 is a part only when it was sent, so a retry of a
// request from before an upgrade still matches.
func turnFingerprint(b TurnRequest) string {
	parts := []string{"turn request",
		"session=" + strconv.Quote(b.Session),
		"agent=" + strconv.Quote(string(b.Agent)),
		"prompt=" + strconv.Quote(b.Prompt),
		"model=" + strconv.Quote(b.Model),
		"timeout_minutes=" + strconv.Itoa(b.TimeoutMinutes),
		"folder=" + strconv.Quote(b.Folder),
		"folder_ref=" + strconv.Quote(b.FolderRef),
		"on=" + strconv.Quote(b.On)}
	if b.Report != "" {
		parts = append(parts, "report="+strconv.Quote(b.Report))
	}
	return requestHash(parts...)
}

// turnScope is the scope of a turn request's idempotency key: a key belongs
// to its caller, so the same key from another caller is another key and
// never finds that caller's turn (as Stripe scopes a key to its account). A
// turn token's caller is its asking session: every turn of that session,
// and nothing else (not a sibling, a parent, or a session it opened). The
// person's caller is the person, scope "": whichever of the person's API
// keys sends it (TestTurnRetryThroughAnotherKeyFindsTheTurn: from 0.6.17 a
// retry through another of the person's keys finds its turn, since a 409
// there ran turns twice). The queue keeps the key as sent and indexes it in
// its scope (queue.Asked), so every reader is shown the key as sent.
func turnScope(c *caller) string {
	if c == nil || c.Turn == "" {
		return ""
	}
	return "session/" + c.Session
}

// errPlanTaken: the record already holds another session for the plan's key,
// or another agent for its session. Answered 500, as no request can make it.
var errPlanTaken = errors.New("api: the planned session is taken")

// namedFolder is the folder a turn names, by its name or its reference, and
// its machine, read from the machines' reports (runnerReports, the rows GET
// /api/v0/runners lists, with only the folders the caller may reach). on,
// when sent, is a machine's id or, when no machine has that id, its name: an
// id always wins over another machine's name, as an agent's id does. Only
// on's machines' folders count. A folder its machine reports missing is
// never picked. None is 400 and two or more are 409, each naming what was
// asked and, for 409, every match and how to pick one.
func (a *API) namedFolder(r *http.Request, name, ref, on string) (folderRef, machine string, status int, msg string, err error) {
	reports, _, err := a.runnerReports(r)
	if err != nil {
		return "", "", 0, "", err
	}
	where := ""
	if on != "" {
		var byID, byName []RunnerInfo
		for _, m := range reports {
			switch {
			case m.ID == on:
				byID = append(byID, m)
			case m.Name == on:
				byName = append(byName, m)
			}
		}
		switch {
		case len(byID) > 0:
			reports = byID
		case len(byName) > 0:
			reports = byName
		default:
			return "", "", http.StatusBadRequest, "no machine has the name or id " + strconv.Quote(on) + "; GET /api/v0/runners lists them", nil
		}
		where = " on machine " + strconv.Quote(on)
	}
	asked := "the folder named " + strconv.Quote(name)
	if ref != "" {
		asked = "folder_ref " + ref
	}
	type match struct{ ref, machine, machineName string }
	var found, missing []match
	seen := map[string]bool{}
	for _, m := range reports {
		for _, f := range m.Folders {
			if (ref != "" && f.Ref != ref) || (ref == "" && f.Name != name) || seen[f.Machine+"/"+f.Ref] {
				continue
			}
			seen[f.Machine+"/"+f.Ref] = true
			if f.Missing {
				missing = append(missing, match{f.Ref, f.Machine, m.Name})
			} else {
				found = append(found, match{f.Ref, f.Machine, m.Name})
			}
		}
	}
	list := func(ms []match) string {
		slices.SortFunc(ms, func(x, y match) int {
			return strings.Compare(x.machineName+"\x00"+x.machine+"\x00"+x.ref, y.machineName+"\x00"+y.machine+"\x00"+y.ref)
		})
		parts := make([]string, len(ms))
		for i, f := range ms {
			parts[i] = f.ref + " on machine " + strconv.Quote(f.machineName) + " (" + f.machine + ")"
		}
		return strings.Join(parts, ", ")
	}
	switch {
	case len(found) == 1:
		return found[0].ref, found[0].machine, 0, "", nil
	case len(found) == 0 && len(missing) > 0:
		return "", "", http.StatusBadRequest, asked + where + " is missing on its machine: " + list(missing) + "; GET /api/v0/folders lists the folders", nil
	case len(found) == 0 && ref != "":
		return "", "", http.StatusBadRequest, "no machine reports " + asked + where + "; GET /api/v0/folders lists the folders", nil
	case len(found) == 0:
		return "", "", http.StatusBadRequest, "no folder named " + strconv.Quote(name) + where + "; GET /api/v0/folders lists them", nil
	}
	machines := map[string]bool{}
	for _, f := range found {
		machines[f.machine] = true
	}
	pick := "; send on with the machine's name or id"
	switch {
	case len(machines) == 1:
		pick = "; send folder_ref" // on cannot tell two folders of one machine apart
	case on != "":
		pick = "; send on with the machine's id" // machines that share on's name
	}
	if ref == "" && len(machines) > 1 {
		pick += ", or folder_ref"
	}
	return "", "", http.StatusConflict, asked + where + " names " + strconv.Itoa(len(found)) + " folders: " + list(found) + pick, nil
}
