package queue

// No turn runs in the box (0.8, #915), and unboxed is the one place that says
// so. Every job control writes goes through it, so new, retried, delivered, timer
// and automation turns do; and so does every job it reads (scanJob), so one an
// earlier release queued for the box runs without it, its row unchanged.
//
// What an agent, a request, a key's lines or a stored job say of the box decides
// nothing here.

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/staysup/agentbus/harness"
)

// noBoxWord is what a turn's job says of the box on the wire (Spec.AgentBox).
const noBoxWord = "none"

// unboxed is spec, a job's of kind, as it runs. A turn's job says none in words: a
// runner of 0.7.8 builds the box for one that says nothing. What else a stored job
// says of the box or its wall is never read (Spec.Wall). A boxed scratch is a
// scratch like any other.
func unboxed(kind string, spec Spec) Spec {
	if kind == KindTurn {
		spec.AgentBox = noBoxWord
	}
	return spec
}

// isCommand says a turn of spec runs a command line and no model (the shell,
// harness.Info.NoModel). It is no agent's: it has no row, no mode and no key of
// its own, and acts with its caller's key (callerKey).
func isCommand(spec Spec) bool {
	h, ok := harness.Get(spec.Harness)
	return ok && h.Info().NoModel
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

// refuseStart ends job j, taken by attempt a and not started, as failed for
// reason, with why and its status: the end of a job this version does not run
// (turnRefusal).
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
