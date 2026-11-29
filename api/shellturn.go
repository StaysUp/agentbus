package api

// A turn of a harness with no model (the shell, harness.Info.NoModel) runs
// one command line: run_command asks for one in a workspace made from the
// asking turn's copy (apps.go, workspacefork.go). It is held to what POST
// /api/v0/commands held a command to, here, before anything is queued: only an
// agent's turn may ask for it, it never gets more than that turn may do, and
// the turn's command rules decide its line.

import (
	"net/http"
	"strings"

	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// shellNotFirst refuses a shell turn in a session that already has turns.
const shellNotFirst = "agent shell runs only in a new session: this session already has turns. Make a session (POST /api/v0/sessions) and send it there"

// sessionHasTurns says the session has a turn, queued, running or ended, in
// the queue or in the record.
func (a *API) sessionHasTurns(session string) (bool, error) {
	jobs, err := a.cfg.Queue.List(queue.DefaultTeam, queue.Filter{Session: session, Kind: queue.KindTurn}, 1)
	if err != nil || len(jobs) > 0 {
		return len(jobs) > 0, err
	}
	list, err := a.cfg.Store.Turns(store.TurnQuery{Session: session, Limit: 1})
	return len(list.Turns) > 0, err
}

// shellTurn checks a no-model turn's prompt, its caller and its time limit,
// and answers the limit in seconds, or false once it has answered why not.
func (a *API) shellTurn(w http.ResponseWriter, c *caller, body *TurnRequest) (int64, bool) {
	if strings.TrimSpace(body.Prompt) == "" || len(body.Prompt) > MaxCommandLine || strings.ContainsRune(body.Prompt, 0) {
		writeError(w, http.StatusBadRequest, commandBadLine)
		return 0, false
	}
	minutes := body.TimeoutMinutes
	if minutes == 0 {
		minutes = DefaultCommandMinutes
	}
	if c.Turn == "" || c.Session == "" {
		writeError(w, http.StatusForbidden, commandOnlyTurns)
		return 0, false
	}
	// A shell turn runs its own line and nothing else, so it starts a session
	// of its own: in a session with earlier turns, its engine would be handed
	// their conversation, which no rule checked (review P1, 2026-11-28).
	earlier, err := a.sessionHasTurns(body.Session)
	if err != nil {
		a.internal(w)
		return 0, false
	}
	if earlier {
		writeError(w, http.StatusConflict, shellNotFirst)
		return 0, false
	}
	// It never gets more than the asking turn itself may do: the one rule is
	// harness.CommandLimit, which the asking turn's runner decided at its
	// launch and recorded on its turn.started.
	may, beyond, found, err := a.cfg.Store.TurnCommands(c.Session, c.Turn)
	switch {
	case err != nil:
		a.internal(w)
		return 0, false
	case !found:
		writeError(w, http.StatusForbidden, commandNoStart)
		return 0, false
	case !may && beyond == "":
		writeError(w, http.StatusForbidden, commandLimitUnknown)
		return 0, false
	case !may:
		refuseLimit(w, beyond)
		return 0, false
	}
	// The turn's own command rules decide the line, as the gateway decides its
	// shell commands; one held for a person is refused, since no one is there.
	rules := gateway.Rules{Allow: c.rules.Allow, Ask: c.rules.Ask, Forbid: c.rules.Forbid, Unlisted: gateway.Ask}
	if c.limits.gated() {
		switch dec, rule := gateway.DecideCommand(rules, body.Prompt); dec {
		case gateway.Refuse:
			writeError(w, http.StatusForbidden, commandRefusedPrefix+quoteRule(rule))
			return 0, false
		case gateway.Ask:
			writeError(w, http.StatusForbidden, commandNeedsPerson)
			return 0, false
		}
	}
	return int64(minutes) * 60, true
}
