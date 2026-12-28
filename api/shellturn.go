package api

// A turn of a harness with no model (the shell, harness.Info.NoModel) runs
// one command line. Two callers may ask for one:
//
//   - The person, with an API key: a "!" line in a session's chat. It is
//     a turn of that session, in its workspace, queued behind its earlier
//     turns like any turn, so it sees the agent's edits and what it writes is
//     the session's work to review and apply. The session's box holds it too.
//   - An agent's turn: run_command asks for one in a workspace made from the
//     asking turn's copy (apps.go, workspacefork.go). It is held to its asking
//     turn here, before anything is queued: it starts a session of its own,
//     and it never gets more than that turn may do.
//
// Who may ask for one is its key's to say: runShell for the person's line,
// runCommand for an agent's (turnpolicy.go). No rule reads the line itself.

import (
	"net/http"
	"strings"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// A command line's time limits, in minutes.
const (
	DefaultCommandMinutes = 30
	MaxCommandMinutes     = 240
)

// MaxCommandLine bounds a command line, in bytes.
const MaxCommandLine = 16 << 10

// Refusals of a shell turn. Fixed wording.
const (
	commandBeyondTurn   = "AgentBus runs a command with no wall of its own yet, so it runs one only where it would get no more than your turn may do, and here it would: "
	commandLimitUnknown = "your turn's runner runs an agentbus from before commands, so its record does not say what a command of your turn may do, and the command does not run; run it in your own shell"
	commandNoStart      = "control's record holds no start of your turn, so it cannot say what a command of your turn may do, and the command does not run"
	commandBadLine      = "command is required: from 1 byte to 16 KiB, no NUL byte"
	commandBadTimeout   = "timeout_minutes must be from 1 to 240"
	commandNoWorkspace  = "your session has no workspace to run a command in"
)

// refuseLimit refuses a command that would get more than its turn may do.
func refuseLimit(w http.ResponseWriter, limit string) {
	writeError(w, http.StatusForbidden, commandBeyondTurn+limit)
}

// shellNotFirst refuses an agent's shell turn in a session that already has
// turns.
const shellNotFirst = "an agent's turn runs agent shell only in a new session: this session already has turns. Call run_command, which makes one in a copy of your workspace"

// firstOnly says a shell turn of caller c must be its session's first: an
// agent's (it has a turn) must, and the person's own line runs in any session.
func firstOnly(c *caller) bool { return c.Turn != "" }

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

// betweenShellReads, when set (by a test only), runs between the early
// check's first read and its second: a turn made then.
var betweenShellReads func()

// shellTurn checks a no-model turn's prompt, its caller and its time limit,
// and answers the limit in seconds, or false once it has answered why not.
func (a *API) shellTurn(w http.ResponseWriter, c *caller, body *TurnRequest, key queue.Asked) (int64, bool) {
	if strings.TrimSpace(body.Prompt) == "" || len(body.Prompt) > MaxCommandLine || strings.ContainsRune(body.Prompt, 0) {
		writeError(w, http.StatusBadRequest, commandBadLine)
		return 0, false
	}
	minutes := body.TimeoutMinutes
	if minutes == 0 {
		minutes = DefaultCommandMinutes
	}
	if !firstOnly(c) {
		// The person's own line, in any session the grant reaches, after its
		// earlier turns: a turn with no model reads no conversation (run:
		// ByNone), so none of it reaches the line. It is its own action,
		// runShell, at permissions (DESIGN_policy.md section 4), decided with
		// the turn's other checks (decideTurn): the "!" line is the person's, and only a
		// key whose policy allows it sends one.
		return int64(minutes) * 60, true
	}
	if c.Session == "" {
		writeError(w, http.StatusForbidden, commandNoStart)
		return 0, false
	}
	// An agent's shell turn starts a session of its own, in a fork of its
	// copy, so it never writes the copy its asking turn is still writing (one
	// writer per copy). Earlier its engine was also handed the session's
	// conversation (review P1, 2026-11-28); a turn with no model now takes
	// none (run: ByNone).
	// A retry (its key already made a turn) is not a second turn: the queue
	// answers it with the first, or 409 when its fields differ (review P2,
	// 2026-11-28: checked first, a retry was refused by the turn it had made).
	// This read answers early, and covers turns only the record holds; it
	// does not hold for turns sent at once (#159), so the queue checks again
	// in the write that makes the job (queue.CreateFirstTurn).
	// The session's turns are read first and the key after. Both only ever
	// become true, and a turn's key is written with its job, before the
	// record can hold the turn, so a request that finds a turn its own key
	// made also finds that key. Read the other way round, a request could
	// miss its key, then find the turn a request with the same key made
	// between the two reads, and get 409 (review of #314, 2026-12-08).
	earlier, err := a.sessionHasTurns(body.Session)
	if err != nil {
		a.internal(w)
		return 0, false
	}
	if betweenShellReads != nil {
		betweenShellReads()
	}
	if earlier {
		retry, err := a.cfg.Queue.HasAskedKey(queue.DefaultTeam, key)
		if err != nil {
			a.internal(w)
			return 0, false
		}
		if !retry {
			writeError(w, http.StatusConflict, shellNotFirst)
			return 0, false
		}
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
	return int64(minutes) * 60, true
}
