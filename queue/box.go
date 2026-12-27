package queue

// Whether a turn runs with no box (DESIGN_one_permission_system.md, section 4).
//
// Every turn runs in the box, a wall its runner builds around its processes.
// A turn runs with none only when three things hold:
//
//   - it works in the folder as it is, or in scratch, which holds nothing of
//     the person's. A copy is always walled: its promise is
//     that the person's folder changes only by an apply, and a turn that gets
//     past the wall can write the folder. So a Direct agent asked in a Copy
//     workspace is in the box there, whatever it asks;
//   - its agent asks (Spec.AgentBox): a saved agent by its box: none, frozen
//     on the job as its mode is. A turn on no saved agent has no such field,
//     so it runs as its asker does (builtInBox);
//   - the key it acts with allows it (policy.BoxAsk).
//
// The key is read once, in Start, by the very lines the attempt is pinned with
// (pinLines): a running turn keeps what it started with, and a change of the
// key holds from the next turn. A turn whose key says no ends failed there,
// with the line named. Control ends it, not the runner, so a runner of any
// version starts nothing.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/staysup/agentbus/policy"
)

// NoBox says a job of kind with spec is a turn that asks for no box where one
// may go without. Anything else, a job that says nothing included, is not.
func NoBox(kind string, spec Spec) bool {
	return kind == KindTurn && spec.AgentBox == policy.BoxNone && (spec.Scratch != "" || TurnMode(kind, spec) == ModeDirect)
}

// builtInBox is the box a turn on no saved agent asks for (a harness named by
// itself, a command line): the one the turn that asked for it, or that made
// the on delivering to it, runs in. So a turn in the box cannot step out of it
// by handing a command to the shell. One no turn asked for is the person's
// own, and asks for none, as it always ran.
func builtInBox(db rowReader, team string, l Links) (string, error) {
	turn := askerTurn(l)
	if turn == "" {
		return policy.BoxNone, nil
	}
	var kind, raw string
	err := db.QueryRow(`SELECT kind, spec FROM jobs WHERE team = ? AND turn = ?`, team, turn).Scan(&kind, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil // an asker no job holds: the box
	}
	if err != nil {
		return "", fmt.Errorf("queue: read job: %w", err)
	}
	var spec Spec
	if json.Unmarshal([]byte(raw), &spec) != nil || !NoBox(kind, spec) {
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
	res, _ := json.Marshal(Result{Refused: "the agent asks to run with no box (box: none), and its key does not allow it: " + d.Rule +
		". Change the key's policy, or take box: none off the agent", Status: 403})
	if _, err := tx.Exec(`UPDATE attempts SET state = ?, ended = ?, reason = ?, result = ? WHERE id = ?`,
		Failed, nanos(now), ReasonNoBox, string(res), a.ID); err != nil {
		return fmt.Errorf("queue: write attempt: %w", err)
	}
	if _, err := tx.Exec(`UPDATE jobs SET state = ?, reason = ?, result = ?, updated = ?, ended = ? WHERE id = ?`,
		Failed, ReasonNoBox, string(res), nanos(now), nanos(now), j.ID); err != nil {
		return fmt.Errorf("queue: write job: %w", err)
	}
	return committed{ErrStale}
}
