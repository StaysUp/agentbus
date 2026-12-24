package api

// GET /api/v0/approvals and POST /api/v0/approvals/{id}: the commands a person
// must answer. The gateway sees a tool call whose command matches an ask entry
// of permissions.toml (gateway/guard.go) and records it as an approval.requested
// event; it then HOLDS the model's reply at that call (H1) and polls this
// decision, releasing the call on an allow so the agent runs it in the SAME
// turn, or refusing it on a refuse or a 60 s timeout. Control derives the
// pending list from the record — a requested with no approval.decided for the
// same id — so the gateway that holds it may run on a separate runner, which
// reads the decision back through the runner protocol. Allow and once both
// release the held call; always additionally adds an allow entry for what was
// approved (never a wildcard) and takes the entries naming it out of ask, for
// later turns; refuse records the decision only.
// There is NO continuation turn (his call, 2026-11-17: an allow runs in the
// turn already held, and a refusal must not cost an extra turn). No token or
// header value is in the answer.

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/settings"
)

// HeldCall is one held reply in GET /api/v0/approvals.
type HeldCall struct {
	ID        string    `json:"id" doc:"Answer it with POST /api/v0/approvals/{id}."`
	Session   string    `json:"session" doc:"The session whose turn asked."`
	Turn      string    `json:"turn,omitempty" doc:"The turn the gateway is holding for this approval; an allow releases its reply so the agent runs the command in that same turn."`
	Agent     string    `json:"agent,omitempty" doc:"The session's agent (harness) that asked, such as claude; a cockpit shows its product name. Absent for a session no run started."`
	ToolID    string    `json:"tool_id,omitempty" doc:"The model's id for the tool call."`
	ToolName  string    `json:"tool_name,omitempty" doc:"The shell tool's name, such as Bash."`
	Commands  []string  `json:"commands" doc:"Every held command in the reply, in order: a cockpit shows one card with a row per command, joining them for a glance where it wants one line. One answer (once, always or refuse) covers them all."`
	Rule      string    `json:"rule" doc:"The first of rules, for a client that shows one; empty when rules is."`
	Rules     []string  `json:"rules" doc:"Every entry an \"always\" adds to the allow list, each once, in order: exactly what an always on this approval writes, nothing more. For each command, the ask entry it matched, or one suggested from a command on no list or held only by a wildcard: its program and subcommand as the guard reads them (git -C repo status suggests git status), never the program alone where the subcommand cannot be read; or tool:<name> for a tool call. Never a wildcard. Empty when nothing clean can be suggested (a run-time command, an option before any subcommand, or a line the shell cannot parse): always then adds nothing."`
	Requested time.Time `json:"requested" doc:"When the command was refused and recorded."`
}

// HeldCalls is the answer to GET /api/v0/approvals.
type HeldCalls struct {
	Approvals []HeldCall `json:"approvals" doc:"The commands waiting for you, oldest first. Empty when none waits."`
}

// Decision is the body of POST /api/v0/approvals/{id}.
type Decision struct {
	Decision string `json:"decision" doc:"once releases the held call so the agent runs these commands in the same turn and writes nothing to the settings; always releases them and also adds the approval's rules to allow and takes them out of ask in the settings, for later turns (a tool's rule is tool:<name>, which takes only tool:<name> entries out of ask; a wildcard such as * or tool:* is never added or taken out, so it keeps asking for every other call, and a named allow entry wins over it); refuse refuses the held call and leaves the settings unchanged. No continuation turn is started for any of them. (allow is the old name for always.)"`
}

// heldReply is what control reads back from an approval.requested event to list
// and to answer it.
type heldReply struct {
	id        string
	session   string
	turn      string
	toolID    string
	toolName  string
	commands  []string
	rules     []string
	requested time.Time
}

func heldReplyOf(e event.Event) heldReply {
	return heldReply{
		id: e.Approval, session: e.Session, turn: e.Turn, toolID: e.ToolID,
		toolName: e.ToolName, commands: e.Commands, rules: e.Rules, requested: e.Time,
	}
}

// heldCall builds the listed approval. agent is the session's harness (such as
// claude), which the person sees as the agent that asked; it is not the shell
// tool the command came from (that stays in ToolName).
func (h heldReply) heldCall(agent string) HeldCall {
	rules := alwaysAdds(h)
	return HeldCall{
		ID: h.id, Session: h.session, Turn: h.turn, Agent: agent,
		ToolID: h.toolID, ToolName: h.toolName,
		Commands: h.commands, Rule: firstOf(rules), Rules: rules, Requested: h.requested.UTC(),
	}
}

// pending reads the record and returns the approvals not yet decided, oldest
// first.
func (a *API) pendingApprovals() (replies []heldReply, err error) {
	evs, err := a.cfg.Store.ApprovalEvents()
	if err != nil {
		return nil, err
	}
	decided := map[string]bool{}
	for _, e := range evs {
		if e.Kind == event.ApprovalDecided {
			decided[e.Approval] = true
		}
	}
	for _, e := range evs {
		if e.Kind != event.ApprovalRequested || e.Approval == "" || decided[e.Approval] {
			continue
		}
		replies = append(replies, heldReplyOf(e))
	}
	return replies, nil
}

// GET /api/v0/approvals
func (a *API) listApprovals(w http.ResponseWriter, r *http.Request) {
	if !noBody(w, r) {
		return
	}
	if s := r.URL.Query().Get("state"); s != "" && s != "pending" {
		writeError(w, http.StatusBadRequest, `state must be "pending" or left out; decided commands are in the events`)
		return
	}
	replies, err := a.pendingApprovals()
	if err != nil {
		a.internal(w)
		return
	}
	out := []HeldCall{}
	harnessOf := map[string]string{} // one lookup per session, not per command
	c := callerOf(r)
	every := c.everywhere()
	for _, h := range replies {
		// A held call is its turn's: one the caller's policy may not read in
		// its session is left out. A turn token sees the held calls of the
		// sessions its reach holds; it never answers one (decideApproval is
		// at permissions).
		if !c.keepsIn("listApprovals", h.session) {
			continue
		}
		if !every {
			in, err := c.reaches(run.InSession(h.session))
			if err != nil {
				a.internal(w)
				return
			}
			if !in {
				continue
			}
		}
		agent, ok := harnessOf[h.session]
		if !ok {
			agent, err = a.cfg.Store.SessionHarness(h.session)
			if err != nil {
				a.internal(w)
				return
			}
			harnessOf[h.session] = agent
		}
		out = append(out, h.heldCall(agent))
	}
	writeJSON(w, http.StatusOK, HeldCalls{Approvals: out})
}

// POST /api/v0/approvals/{id}
func (a *API) decideApproval(w http.ResponseWriter, r *http.Request, id string) {
	var body Decision
	if !decodeObject(r, &body) {
		writeError(w, http.StatusBadRequest, `the body must be one JSON object with decision: "once", "always" or "refuse"`)
		return
	}
	// once: run the commands this continuation turn only, settings unchanged.
	// always: move the matched entries to allow (from now on) and continue.
	// refuse: record only. ("allow" is the old name for "always".)
	var once, always bool
	decision := body.Decision
	switch decision {
	case "once":
		once = true
	case "always", "allow":
		always, decision = true, "always"
	case "refuse":
	default:
		writeError(w, http.StatusBadRequest, `decision must be "once", "always" or "refuse"`)
		return
	}
	// Claim it first, so two answers at once (two tabs, a retry) do not both
	// move the settings or start two continuations. The claim is in-process;
	// approval.decided in the record is the durable "answered" mark.
	if !a.claimApproval(id) {
		writeError(w, http.StatusConflict, "that command is already being answered")
		return
	}
	done := false
	defer func() {
		if !done {
			a.releaseApproval(id)
		}
	}()
	// Read the held reply from the record, and whether it was answered already.
	// A late answer to a hold that already ended (a firm-deadline timeout or a
	// close is on the record) finds it decided and is refused here, the same as
	// any answered command — no special case (his call, 2026-11-18: too complex
	// for a rare edge).
	h, exists, decided, err := a.approvalByID(id)
	if err != nil {
		a.internal(w)
		return
	}
	// Answered already is a conflict, the same as an answer still in progress
	// (the claim above): which of the two a second answer meets is timing, and
	// it gets one reply. 404 is only for no command by that id.
	if !exists {
		writeError(w, http.StatusNotFound, "no command by that id")
		return
	}
	if decided {
		writeError(w, http.StatusConflict, "that command was answered already")
		return
	}
	// The answer lets a held call of a turn run, or refuses it: the caller's
	// policy decides decideApproval on that turn, in its session.
	if !callerOf(r).decideIn(a, w, "decideApproval", h.session) {
		return
	}
	// Do the work before recording the answer, so a failure leaves it pending
	// to try again rather than losing it. always moves the matched entries to
	// allow, for the turns after this one; once changes no settings.
	_ = once
	var settingsErr bool
	err = a.withLive(r, func() error {
		if always {
			if err := a.allowCommandsAs(alwaysAdds(h), actorOf(r)); err != nil {
				settingsErr = true
				return err
			}
		}
		// H1: no continuation turn. The gateway holds the model's reply at the Ask
		// call and polls this decision; an allow releases the call so the agent runs
		// it in the SAME turn, a refuse or a timeout refuses it. A held reply learns
		// the answer from this recorded decision. An old or remote approval with no
		// live hold just records the answer — no automatic next turn, which would
		// cost turns the agent may no longer need (his call, 2026-11-17).
		return a.recordDecision(h, decision, "a person", jobs.EventBy(askedBy(r)))
	})
	if writeRevoked(w, err) {
		return
	}
	if err != nil {
		if settingsErr {
			writeError(w, http.StatusInternalServerError, "the approval could not be written to the settings")
			return
		}
		a.internal(w)
		return
	}
	done = true
	a.releaseApproval(id)
	w.WriteHeader(http.StatusNoContent)
}

// approvalByID reads one held reply from the record by its id, and whether a
// decision for it was recorded already.
func (a *API) approvalByID(id string) (h heldReply, exists, decided bool, err error) {
	evs, err := a.cfg.Store.ApprovalEvents()
	if err != nil {
		return heldReply{}, false, false, err
	}
	for _, e := range evs {
		if e.Approval != id {
			continue
		}
		switch e.Kind {
		case event.ApprovalRequested:
			exists = true
			h = heldReplyOf(e)
		case event.ApprovalDecided:
			decided = true
		}
	}
	return h, exists, decided, nil
}

// recordDecision writes approval.decided for a held reply: Approval ties it to
// its request, and the text says how it ended (once, always or refuse) and who
// answered.
// actor is who answered, as the record names actors (event.By): the person
// through the key control named, or a Direct agent's turn.
func (a *API) recordDecision(h heldReply, decision, by string, actor *event.By) error {
	e := event.Event{
		Kind:     event.ApprovalDecided,
		Session:  h.session,
		Turn:     h.turn,
		Approval: h.id,
		ToolID:   h.toolID,
		Rule:     firstOf(h.rules),
		Text:     decisionText(decision, by),
		By:       actor,
	}
	e.ID, e.Time = newEventID(), a.cfg.Now().UTC()
	_, _, err := a.cfg.Store.Append(e)
	return err
}

// claimApproval reserves an id for one in-flight answer; false means another
// answer holds it (a 409). releaseApproval frees it.
func (a *API) claimApproval(id string) bool {
	a.decidingMu.Lock()
	defer a.decidingMu.Unlock()
	if a.deciding[id] {
		return false
	}
	if a.deciding == nil {
		a.deciding = map[string]bool{}
	}
	a.deciding[id] = true
	return true
}

func (a *API) releaseApproval(id string) {
	a.decidingMu.Lock()
	delete(a.deciding, id)
	a.decidingMu.Unlock()
}

// allowCommands writes an "always": each rule is added to the allow list and
// taken out of the ask list, the same change PATCH /api/v0/settings/permissions
// makes, so the runner reads it as allowed from the next turn. A tool rule
// (tool:<name>) also takes out every ask entry naming that tool, in any form,
// so none is left to ask again. A wildcard ("*", "tool:*") is never added or
// taken out: a person approved one call, not everything the wildcard covers.
// An approval recorded before this rule may still carry one; it is skipped.
func (a *API) allowCommands(rules []string) error { return a.allowCommandsAs(rules, nil) }

// allowCommandsAs is allowCommands, its settings change made by the actor by
// (the record's by in JSON; nil names nobody).
func (a *API) allowCommandsAs(rules []string, by json.RawMessage) error {
	var add []string
	for _, r := range rules {
		if !gateway.WildcardRule(r) && !contains(add, r) {
			add = append(add, r)
		}
	}
	if a.cfg.Settings == nil || len(add) == 0 {
		return nil
	}
	// Retry on a concurrent change (another allow, or a settings edit): read,
	// change, write, and read again if the version moved under us.
	for try := 0; try < 8; try++ {
		p, v, err := a.cfg.Settings.Policy()
		if err != nil {
			return err
		}
		drop := append([]string{}, add...)
		for _, r := range add {
			if strings.HasPrefix(r, "tool:") {
				drop = append(drop, gateway.MatchingRules(p.Ask, r)...)
			}
		}
		change := settings.Policy{Allow: union(p.Allow, add), Ask: without(p.Ask, drop)}
		if _, _, err = settings.ChangePolicy(settings.As(a.cfg.Settings, by), change, v); !errors.Is(err, settings.ErrChanged) {
			return err
		}
	}
	return settings.ErrChanged
}

// alwaysRules are what an "always" on h adds to allow. A tool call's approval
// (made by control's tool gate) adds tool:<name> only, whatever its record
// names: one recorded before 0.6.12 named the bare tool, which would also
// allow a shell command of that name.
func alwaysRules(h heldReply) []string {
	if isToolApproval(h.id) && h.toolName != "" {
		return []string{gateway.ToolRule(h.toolName)}
	}
	return h.rules
}

// alwaysAdds are the entries an "always" on h writes to allow, each once and
// never a wildcard: the one list both the approval's listing (rules) and the
// answer read, so a person is shown every entry an always adds and nothing
// is added that was not shown (#277).
func alwaysAdds(h heldReply) []string {
	out := []string{}
	for _, r := range alwaysRules(h) {
		if r != "" && !gateway.WildcardRule(r) && !contains(out, r) {
			out = append(out, r)
		}
	}
	return out
}

// decisionText says how an approval ended, for approval.decided: allowed once,
// allowed from now on, or refused, and by whom.
func decisionText(decision, by string) string {
	verb := "refused"
	switch decision {
	case "once":
		verb = "allowed once"
	case "always":
		verb = "allowed from now on"
	}
	if by != "" {
		return verb + " by " + by
	}
	return verb
}

func firstOf(s []string) string {
	if len(s) > 0 {
		return s[0]
	}
	return ""
}

// without is list with every entry in drop removed.
func without(list, drop []string) []string {
	out := []string{}
	for _, s := range list {
		if !contains(drop, s) {
			out = append(out, s)
		}
	}
	return out
}

// union is list with every entry of add it does not already hold appended.
func union(list, add []string) []string {
	out := append([]string{}, list...)
	for _, s := range add {
		if !contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
