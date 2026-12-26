package api

// Turn tokens. POST /api/v0/turns gives each turn its own token, in its agent
// CLI's environment (harness.ToolsKeyEnv), the same for every agent: its tool
// server client sends it, and the agent calls AgentBus through tools. With it the
// agent does what the key it acts with may do, as that key was when the turn
// started (policy.Decide), and nothing else says what it may (authority.go).
// Each result it asks for comes back to a session as a later turn, delivered by
// an on row the ask path registers (queue/on.go, FireOns).
//
// No turn's token archives a session: an archive removes files, and only the
// person makes one (rename.go).
//
// Two things about a turn are no action a line could name. Where it sends work:
// down its own branch of its request tree (inBranch). And where its edits land,
// by its workspace's mode, which its job names (jobs.TurnGrant): one that works
// in a copy puts work only in its own workspace and those its session made
// (worksIn), and makes workspaces only of its own folders (workspaceAuthority,
// workspaces.go). A turn that works in the folder as it is puts work anywhere,
// as the person does.
//
// A request tree is the person's session (its root) and every session work
// asked for from it, at any depth (queue.Chain). It decides no read.
//
// Control mints each token for one attempt of one job (jobs/tokens.go) and
// keeps none: it works while that attempt is current and the turn's child
// runs.

import (
	"net/http"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/store"
)

// Refusals a turn token gets. Fixed wording: they never quote the request.
const (
	// turnEditsRefused, turnDeliverRefused: a copy that is not the turn's own
	// (worksIn).
	turnEditsRefused   = "a turn that works in a copy changes only its own copy and the copies its session made: this workspace is neither"
	turnDeliverRefused = "a turn that works in a copy has replies delivered only to sessions of its own workspace and of the workspaces its session made: each reply starts a turn there"
	turnSessionTwice   = "send session once: it names the one session the turn is read in"
	// turnBranchRefused: a turn sent to a session outside the asker's
	// branch (inBranch).
	turnBranchRefused = "a turn token sends work only to its own session and the sessions in its branch: those its session opened, and those below them. " +
		"To ask another agent, open a new session with ask_agent"
)

// ownWorkspace says workspace id is g's own: the workspace of g's session, or
// one g's session made (POST /api/v0/workspaces records who made it). Which
// session made a workspace is read from the record, never held: one owner per
// fact.
func (a *API) ownWorkspace(g run.Grant, id string) (bool, error) {
	own, found, err := a.workspaceOf(g.Session)
	if err != nil || !found {
		return false, err
	}
	if string(own) == id {
		return true, nil
	}
	maker, err := a.cfg.Store.WorkspaceMaker(ids.WorkspaceID(id))
	return err == nil && maker == g.Session, err
}

// askedLinks are the links of work g's turn asks for: the request tree it is
// in, one level deeper, naming g's turn and session as who asked (Chain.By/
// BySession). That is the job's recorded origin; its
// result is delivered by an on row the ask path registers (on.go), not from
// these links.
func askedLinks(g run.Grant) queue.Links {
	return queue.Links{Chain: &queue.Chain{Root: g.Root, Depth: g.Depth + 1, By: g.Turn, BySession: g.Session}}
}

// queueJob reads a job of the default team.
func (a *API) queueJob(id string) (queue.Job, error) {
	if a.cfg.Queue == nil {
		return queue.Job{}, queue.ErrNotFound
	}
	return a.cfg.Queue.Get(queue.DefaultTeam, id)
}

// worksInSession says g may put work in session: its own, or one whose
// workspace g works in (worksIn).
func (a *API) worksInSession(g run.Grant, session string) (bool, error) {
	if session == "" {
		return false, nil
	}
	if g.Direct() || session == g.Session {
		return true, nil
	}
	ws, found, err := a.workspaceOf(session)
	if err != nil || !found {
		return false, err
	}
	return a.worksIn(g, ws)
}

// worksIn says g's edits may land in workspace ws: open a session there, take
// its files into a new copy, or update, discard or close it. It decides no read,
// and nothing about a session itself. A turn that works in the folder as it is,
// and an API key, work anywhere. One that works in a copy works in its own
// workspace and those its session made (ownWorkspace): that its edits land
// there is what its mode says, and no line says "my own"
// (DESIGN_one_permission_system.md, section 9). It goes with the modes, in 0.7.9.
func (a *API) worksIn(g run.Grant, ws ids.WorkspaceID) (bool, error) {
	if g.Direct() {
		return true, nil
	}
	return a.ownWorkspace(g, string(ws))
}

// mayWorkIn is worksIn for a handler: it has answered 403 with why, or 500, when
// it says no.
func (a *API) mayWorkIn(w http.ResponseWriter, c *caller, ws ids.WorkspaceID, why string) bool {
	in, err := a.worksIn(c.Grant, ws)
	switch {
	case err != nil:
		a.internal(w)
	case !in:
		writeError(w, http.StatusForbidden, why)
	}
	return err == nil && in
}

// machineOf is the machine a workspace's folders are on, as its record names
// it. Control has no machine of its own, so a workspace recorded with none
// (one made before machines were named) is on no machine a turn's folders are.
func (a *API) machineOf(ws store.Workspace) string {
	return ws.Machine
}

// askChecks checks a turn token's POST /api/v0/turns body: the turn runs in
// a session in the asker's branch (inBranch), a new one or one that already
// ran, its own too. A turn that names no session opens one (firstTurn), and
// never gets here. A message to a session whose turn is running steers into
// it, as the person's do; to an idle one, it is that session's next turn, in
// the same workspace with its earlier work. It says why not, and has then answered.
func (a *API) askChecks(w http.ResponseWriter, g run.Grant, body *TurnRequest) (queue.Links, bool) {
	refuse := func(msg string) (queue.Links, bool) {
		writeError(w, http.StatusForbidden, msg)
		return queue.Links{}, false
	}
	in, err := a.inBranch(g, body.Session)
	if err != nil {
		a.internal(w)
		return queue.Links{}, false
	}
	if !in {
		return refuse(turnBranchRefused)
	}
	return askedLinks(g), true
}

// inBranch is the tree rule for which sessions a turn may send work to (his
// call, 2026-12-10): its own session, a session its session opened, or one
// that sits below those, at any depth, and only one whose policy is within
// the turn's: a turn in a copy sends no work to a session in the folder as it
// is (policy.Policy.Within, the one check of two modes). A sibling's
// session, the asker's own asker, and another root's sessions are outside
// it, whatever the turn may read.
func (a *API) inBranch(g run.Grant, session string) (bool, error) {
	if session == "" || g.Session == "" {
		return false, nil
	}
	// Up the openers to the top, at any depth: a session seen twice is a
	// loop no record should hold, and ends the walk outside the branch.
	below, seen := session == g.Session, map[string]bool{session: true}
	for s := session; !below; {
		opener, found, err := a.cfg.Store.SessionAsker(s)
		if err != nil || !found || opener == "" || seen[opener] {
			return false, err
		}
		seen[opener] = true
		below, s = opener == g.Session, opener
	}
	if !below {
		return false, nil
	}
	ws, found, err := a.workspaceOf(session)
	if err != nil || !found {
		return false, err
	}
	w, _, _, _, found, err := a.place(ws)
	if err != nil || !found {
		return false, err
	}
	return withinMode(g, w), nil
}

// withinMode says work g sends may run in place w by the tree rule: w gives it
// no more room than g has. It is asked of a session that is there (inBranch) and
// of one a first turn opens (firstTurn).
func withinMode(g run.Grant, w store.Workspace) bool {
	return policy.Of(w.Mode).Within(g.Policy)
}
