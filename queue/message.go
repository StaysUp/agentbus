package queue

// Messages by id (DESIGN_roles section 3, step 4 of 0.6.14). Every turn job
// carries the id of its message (Links.Message), made by control when the job
// is made, and the id of the ask its work answers (Links.Answers), fixed at
// the same time. An answer AgentBus delivers names that ask
// (ResultOf.ReplyTo), read from the job's own row, never worked out later
// from the order of other rows or from the prompt, but for an ask that has
// not reached its session (askedFor).
//
// What a job answers is one fact with one owner, set in the write that makes
// the job (answersOf):
//
//   - a caller's message (the person's, or an agent's ask) answers itself;
//   - a delivered result answers whatever its session was answering when it
//     arrived: the latest message sent to the session. A thread that hears
//     its reviewer and then answers still answers the ask it was given;
//   - a turn that goes on after its vendor could not be reached (retry.go)
//     answers what the failed turn answered, the session's latest.
//
// No later write changes a stored target.
//
// A message withdrawn, or stopped before its turn started, never reached its
// session (neverGivenSQL), so no result's work answers it. A result that comes
// while it waits has it as its target, so it is passed over twice: for a
// result that comes later (answersOf), and for the answer made from the first
// one's work (askedFor). That answer passes over a message that still waits
// too (notGivenSQL): the result can be stopped behind it.

import (
	"database/sql"
	"errors"
	"fmt"
	"math"

	"github.com/staysup/agentbus/ids"
)

// Answering is the id of the ask j's work answers. Empty for work that
// answers no message: a command, or a turn made before 0.6.14.
func (j Job) Answering() ids.MessageID { return j.Links.Answers }

// answersOf is the ask a new turn job of session answers, with links as it
// is made: its own message, unless it is a delivered result, which answers
// the latest message sent to the session (answeredBefore).
func answersOf(tx *sql.Tx, team, session string, links Links) (ids.MessageID, error) {
	if links.ResultOf == nil {
		return links.Message, nil
	}
	return answeredBefore(tx, team, session, math.MaxInt64, neverGivenSQL)
}

// notGivenSQL is a job of the jobs table whose message has not reached its
// session so far: its turn did not start, and no running turn was given it as
// a note. A turn that failed, or whose runner was lost, may have started with
// no word of it here, so its message counts as given.
var notGivenSQL = `((ended IS NULL OR (state = '` + Cancelled + `' AND reason NOT IN ('` + ReasonDelivered + `', '` + ReasonRunnerLost + `'))) AND ` + noTurnSQL + `)`

// neverGivenSQL is one whose message never will: it was withdrawn, or stopped
// before its turn started.
var neverGivenSQL = `(ended IS NOT NULL AND ` + notGivenSQL + `)`

// answeredBefore is the ask session answered when its job of rowid before was
// made: the latest message sent to it until then, but for the jobs skip, which
// is SQL, passes over. It is empty when there is none, or one from before
// 0.6.14. A result is no message of a caller's, and a go-on turn repeats one.
func answeredBefore(tx *sql.Tx, team, session string, before int64, skip string) (ids.MessageID, error) {
	var message sql.NullString
	err := tx.QueryRow(`SELECT json_extract(links, '$.message') FROM jobs
		WHERE team = ? AND session = ? AND kind = ? AND rowid < ? AND json_extract(links, '$.result_of') IS NULL
		AND json_extract(links, '$.retry') IS NULL AND NOT `+skip+` ORDER BY rowid DESC LIMIT 1`, team, session, KindTurn, before).Scan(&message)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("queue: read the ask a session answers: %w", err)
	}
	return ids.MessageID(message.String), nil
}

// askedFor is the ask the answer of job work names: target, the one stored for
// it, unless target has not reached its session: then the latest before it that
// has. Work that is an ask itself is named by its own answer, such as that it
// was stopped.
func askedFor(tx *sql.Tx, team, work string, target ids.MessageID) (ids.MessageID, error) {
	var session string
	var rowid int64
	err := tx.QueryRow(`SELECT session, rowid FROM jobs WHERE team = ? AND kind = ? AND json_extract(links, '$.message') = ?
		AND json_extract(links, '$.retry') IS NULL AND id != ? AND `+notGivenSQL, team, KindTurn, string(target), work).Scan(&session, &rowid)
	if errors.Is(err, sql.ErrNoRows) {
		return target, nil
	}
	if err != nil {
		return "", fmt.Errorf("queue: read the ask an answer names: %w", err)
	}
	return answeredBefore(tx, team, session, rowid, notGivenSQL)
}
