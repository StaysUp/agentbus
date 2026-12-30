package queue

// No turn runs in the box (0.7.9, #915), and unboxed is the one place that says
// so. Every job control writes goes through it, so new, retried, delivered, timer
// and automation turns do; and so does every job it reads (scanJob), so one an
// earlier release queued for the box runs without it, its row unchanged.
//
// What an agent, a request, a key's lines or a stored job say of the box decides
// nothing here. A key whose lines do not allow running without it stops no turn:
// the API and agentbus up warn of it (api/boxkeys.go). Queue.Start would ask
// decideBox, and end the turn with refuseBox, to stop them.
//
// The rest of this file but callerKey, isCommand and refuseStart is how the box was
// decided before, and nothing calls it: NoBox, scratchRefusal, commandOf, askedBox,
// decideBox and refuseBox. It goes next.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/policy"
)

// unboxed is spec, a job's of kind, as it runs: a turn with no box and no wall.
// A turn's job says none in words (AgentBox): a runner of 0.7.8 builds the box for
// one that says nothing. A boxed scratch is a scratch like any other.
func unboxed(kind string, spec Spec) Spec {
	if kind == KindTurn {
		spec.AgentBox = policy.BoxNone
	}
	spec.Wall, spec.ScratchBoxed = "", false
	return spec
}

// NoBox says a job of kind with spec is a turn that asks for no box where one
// may go without. Anything else, a job that says nothing included, is not. In
// a boxed scratch (Spec.ScratchBoxed) nothing goes without: a command runs in
// the box there, and what cannot is refused at its start (scratchRefusal).
func NoBox(kind string, spec Spec) bool {
	return kind == KindTurn && spec.AgentBox == policy.BoxNone && !spec.ScratchBoxed && (spec.Scratch != "" || InFolder(kind, spec))
}

// The refusals of a boxed scratch, each naming scratch own as the way on.
// Fixed wording.
const (
	scratchBoxedAgent = "this session's scratch runs everything in the box: it was asked for with scratch: own, and its first agent ran in the box. " +
		"This agent runs with no box (box: none). Ask it with scratch: own, for an empty scratch of its own"
	scratchBoxedOther = "this session's scratch runs everything in the box (it was asked for with scratch: own), and this work runs with no box. " +
		"Send a command again with run_command, which runs it in the box, or ask for the work with scratch: own, which gives it a scratch of its own"
)

// scratchRefusal is why a job of kind with spec, in a boxed scratch, cannot
// start there, "" when it may: the one decision of every kind of job in such
// a scratch. A turn runs in the box (NoBox), but for an agent that asks for
// none: an agent's own box is never swapped for another. A removal of the
// scratch starts no process. Every other kind is refused: an exec job (the
// run_command of a build before 0.7) runs with no box, and no other kind
// belongs in a scratch.
func scratchRefusal(kind string, spec Spec) string {
	switch {
	case !spec.ScratchBoxed, kind == KindRemove:
		return ""
	case kind == KindTurn && (isCommand(spec) || spec.AgentBox != policy.BoxNone):
		return ""
	case kind == KindTurn:
		return scratchBoxedAgent
	}
	return scratchBoxedOther
}

// isCommand says a turn of spec runs a command line and no model (the shell,
// harness.Info.NoModel). It is no agent's: it has no row, no mode and no key of
// its own, and what an agent's row would say of it is its caller's (callerKey,
// askedBox).
func isCommand(spec Spec) bool {
	h, ok := harness.Get(spec.Harness)
	return ok && h.Info().NoModel
}

// commandOf is spec, a command's asked for with links l, as it may run: on its
// caller's key (callerKey), in its caller's box (askedBox), and in the wall that
// follows.
func commandOf(tx *sql.Tx, team string, spec Spec, l Links) (Spec, error) {
	var err error
	if spec.AgentKey, err = callerKey(tx, team, l); err != nil {
		return spec, err
	}
	if spec.AgentBox, err = askedBox(tx, team, spec, l); err != nil {
		return spec, err
	}
	spec.Wall = WallOf(KindTurn, spec)
	return spec, nil
}

// callerKey is the key a command acts with: that of whoever asks for it with
// links l, the asking turn's (an on's maker is one that asks), or the API key,
// or the root for the person with none. ErrNoAgentKey when none is found: such
// a command is never made, so it never runs on a wider key in its place.
func callerKey(db rowReader, team string, l Links) (key string, err error) {
	switch turn := askerTurn(l); {
	case turn != "":
		key, err = keyOfTurn(db, team, turn)
	case l.MadeBy != "":
		key, err = actingKey(db, team, l.MadeBy)
	default:
		key, err = actingKey(db, team, l.KeyID)
	}
	if err == nil && key == "" {
		err = ErrNoAgentKey
	}
	return key, err
}

// askedBox is the box a new turn of spec asks for with links l, and the one place
// that is decided. The rule: a command runs in its caller's box, so a turn in the
// box cannot step out of it by handing a command over; and so does an agent whose
// box is asker. A caller is in the box when it is a turn that runs in it; the
// person has none. A command asks for none only when the caller's key, the one it
// acts with (spec.AgentKey), allows that too. Any other agent asks as it is saved.
func askedBox(db rowReader, team string, spec Spec, l Links) (string, error) {
	command := isCommand(spec)
	if !command && spec.AgentBox != policy.BoxAsker {
		return spec.AgentBox, nil
	}
	if turn := askerTurn(l); turn != "" {
		var kind, raw string
		err := db.QueryRow(`SELECT kind, spec FROM jobs WHERE team = ? AND turn = ?`, team, turn).Scan(&kind, &raw)
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil // an asker no job holds: the box
		}
		if err != nil {
			return "", fmt.Errorf("queue: read job: %w", err)
		}
		if !NoBox(kind, readSpec(raw)) {
			return "", nil
		}
	}
	if !command {
		return policy.BoxNone, nil
	}
	chain, err := chainOf(db, team, spec.AgentKey)
	if err != nil && !errors.Is(err, ErrTreeRevoked) {
		return "", err
	}
	if !policy.Decide(chain, policy.BoxAsk()).Allow {
		return "", nil
	}
	return policy.BoxNone, nil
}

// decideBox says whether turn job j may start by chain, its key's: yes for one
// in the box, else what the key says of running with none.
func decideBox(j Job, chain []policy.Link) policy.Decision {
	if !NoBox(j.Kind, j.Spec) {
		return policy.Decision{Allow: true}
	}
	return policy.Decide(chain, policy.BoxAsk())
}

// refuseBox ends turn job j, taken by attempt a and not started, as failed: its
// key does not let it run with no box, and d names the line. It never runs in
// the box instead: that would hide the refusal. Its turn.ended is written from
// the job, as every end no runner sent is (jobs.RecordTurnEnds).
func refuseBox(tx *sql.Tx, a Attempt, j Job, d policy.Decision, now time.Time) error {
	const line = "a line of its policy" // in place of one too long to name
	why := event.Named(d.Line(), line, func(line string) string {
		return "the agent runs with no box (box: " + policy.BoxNone + "), and its key does not allow it: " + line + ". " + policy.BoxCure(d.Line())
	})
	if isCommand(j.Spec) {
		why = event.Named(d.Line(), line, func(line string) string {
			return "the command was asked for with no box, and the key it acts with, its caller's, no longer allows that: " + line + ". Send it again, and it runs in the box"
		})
	}
	return refuseStart(tx, a, j, ReasonNoBox, http.StatusForbidden, why, now)
}

// refuseStart ends job j, taken by attempt a and not started, as failed for
// reason, with why and its status: refuseBox's end, and that of a job this version does not run (turnRefusal).
func refuseStart(tx *sql.Tx, a Attempt, j Job, reason string, status int, why string, now time.Time) error {
	res, _ := json.Marshal(Result{Refused: why, Status: status})
	if _, err := tx.Exec(`UPDATE attempts SET state = ?, ended = ?, reason = ?, result = ? WHERE id = ?`,
		Failed, nanos(now), reason, string(res), a.ID); err != nil {
		return fmt.Errorf("queue: write attempt: %w", err)
	}
	if _, err := tx.Exec(`UPDATE jobs SET state = ?, reason = ?, result = ?, updated = ?, ended = ? WHERE id = ?`,
		Failed, reason, string(res), nanos(now), nanos(now), j.ID); err != nil {
		return fmt.Errorf("queue: write job: %w", err)
	}
	return committed{ErrStale}
}
