package queue

// Messages by id (DESIGN_roles section 3, step 4 of 0.6.14). Every turn job
// carries the id of its message (Links.Message), made by control when the job
// is made, and the id of the ask its work answers (Links.Answers), fixed at
// the same time. An answer AgentBus delivers names that ask
// (ResultOf.ReplyTo), read from the job's own row, never worked out later
// from the order of other rows or from the prompt.
//
// What a job answers is one fact with one owner, set in the write that makes
// the job (answersOf):
//
//   - a caller's message (the person's, or an agent's ask) answers itself;
//   - a delivered result answers whatever its session was answering when it
//     arrived: the target of the session's latest turn job. A thread that
//     hears its reviewer and then answers still answers the ask it was given;
//   - a turn that goes on after its vendor could not be reached (retry.go)
//     answers what the failed turn answered. When it goes on with a later
//     failed turn too, it takes that turn's target, the session's latest.
//
// Only that last write changes a stored target, and only a queued go-on
// turn's own: no other row's answer depends on it.

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/staysup/agentbus/ids"
)

// Answering is the id of the ask j's work answers. Empty for work that
// answers no message: a command, or a turn made before 0.6.14.
func (j Job) Answering() ids.MessageID { return j.Links.Answers }

// answersOf is the ask a new turn job of session answers, with links as it
// is made: its own message, unless it is a delivered result, which answers
// the session's current target (that of the session's latest turn job, in
// the order they were made). A session with no turn yet, or only turns from
// before 0.6.14, gives a result no target.
func answersOf(tx *sql.Tx, team, session string, links Links) (ids.MessageID, error) {
	if links.ResultOf == nil {
		return links.Message, nil
	}
	var target sql.NullString
	err := tx.QueryRow(`SELECT json_extract(links, '$.answers') FROM jobs
		WHERE team = ? AND session = ? AND kind = ? ORDER BY rowid DESC LIMIT 1`, team, session, KindTurn).Scan(&target)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("queue: read the ask a session answers: %w", err)
	}
	return ids.MessageID(target.String), nil
}
