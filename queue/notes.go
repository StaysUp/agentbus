package queue

// A note is a short text AgentBus attaches to a running turn, such as "your
// folder changed" for the one-writer Update (plans/DESIGN_one_writer.md,
// section 3), or a message sent to a busy session (a steer, below).
//
// Control keeps it here, the one record of it, until a turn of its session
// has been given it. The turn's runner hears of it on its attempt's start and
// heartbeat answers (jobs.AttemptStarted, jobs.AttemptBeat), as it hears a
// cancel. The runner's gateway adds it to the turn's next main-thread model
// call, and once the vendor accepts that call (a 2xx) records it as a
// context.added piece of kind note, with its place. Control marks the note
// delivered when that event reaches its record (jobs/record.go), or when the
// turn's end names it (End), whichever comes first. A note no call carried
// (the turn ended first, or its harness is one own replay does not serve, agy
// today) stays here, for the session's next turn.
//
// A steer (plans/DESIGN_steer.md). A message sent to a session that has a
// turn not yet ended is a turn job, queued as any message is, and also a
// note that names that job (addSteer), with who sent it and the message's
// id. A running turn is given that note only when it runs on the same agent
// as the message, and no discard, update, close or put-away of the workspace
// waits between the two (pendingNotes, givenSQL); the agent then decides what
// to do with it.
// One rule makes the message reach an agent once, never twice:
//
//   - the note waits only while its job is queued (pendingNote). A job a
//     runner took, or one that ended for any reason, has withdrawn it;
//   - a note given ends its job, if still queued, in the write that marks
//     the note delivered (deliverNotes): cancelled, reason delivered, its
//     result naming the turn that was given it;
//   - a note of a message whose key was revoked is never offered or claimed
//     (revokedNote). Its job ends cancelled, reason revoked. A note a turn
//     already holds a claim on is not offered to it or claimed again either
//     (revokedClaim); its claim stays until the turn's end settles it.
//
// Whichever write comes first wins. They cannot both happen: the job waits in
// its workspace's lane behind the running turn that holds the note, and that
// turn's end names the notes it gave (Finish.Notes) in the write that ends it
// and so frees the lane (End).
//
// The runner claims a message's note before any call carries it (ClaimNotes).
// Control refuses the claim once the job is no longer queued (a cancel, a
// take), or while a barrier of its workspace stands before it and the turn
// holds no claim on it yet (givenSQL). The job waits in the lane behind the
// claiming turn, which ends only by its finish (End) or a lost lease (expire).
// Each settles the turn's claims in the write that frees the lane
// (settleClaims). A finish makes a claim delivered when it names the note (a
// call that carried it got a 2xx), else releases it, and the message runs as
// the next turn. A lost turn cannot say whether a call carried the note, so its
// claims count as delivered: the message reaches the agent at most once, never
// twice (Codex review t_fce357b6dda49306, P1: a lost runner's lane freed while
// the vendor had accepted the note).
//
// opencode does the same: a message to a busy session is a "steer" by
// default, taken at the running turn's next step
// (packages/core/src/session/prompt.ts:52, session/runner/llm.ts:94-120).

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
)

const notesSchema = `
-- A note for a session's running turn (notes.go): turn is the turn it was
-- attached to; delivered, once set, the turn that was given it. A steer's
-- note also names its job, its message and who sent it (addColumns).
CREATE TABLE IF NOT EXISTS notes (
	id        INTEGER PRIMARY KEY AUTOINCREMENT,
	team      TEXT NOT NULL REFERENCES teams(id),
	session   TEXT NOT NULL,
	turn      TEXT NOT NULL,
	text      TEXT NOT NULL,
	created   INTEGER NOT NULL,
	delivered TEXT
);
CREATE INDEX IF NOT EXISTS notes_pending ON notes(session, delivered);
`

// MaxNote bounds a note's text, in bytes.
const MaxNote = 2 << 10

// MaxNotes bounds a session's notes not yet delivered.
const MaxNotes = 20

var (
	// ErrNoteInvalid: a note's text is empty, over MaxNote or not UTF-8.
	ErrNoteInvalid = errors.New("queue: a note needs 1 to 2048 bytes of UTF-8 text")
	// ErrNotesFull: the session has MaxNotes notes not yet delivered.
	ErrNotesFull = errors.New("queue: the session has too many notes waiting")
)

// Note is one note, as a runner gets it.
type Note struct {
	ID   int64  `json:"id"`
	Text string `json:"text"`
	// From and Message, for a steer: who sent the message (the person, an
	// agent's turn, or AgentBus delivering a result) and its id. The runner
	// says who sent it in the text the agent gets (runner/notes.go). A note
	// of AgentBus's own has neither.
	From    *By           `json:"from,omitempty"`
	Message ids.MessageID `json:"message,omitempty"`
}

// What became of a message's note (Links.Steer), set by control when the
// message is made in a session with a turn not yet ended. A message made in
// an idle session has none: it starts at once.
const (
	// SteerOffered: the note waits for the session's running turn on the
	// same agent, at its next main-thread model call, unless a barrier of
	// the workspace stands before the message (givenSQL): then it runs
	// after the barrier, as a turn of its own.
	SteerOffered = "offered"
	// SteerTooLong: no note, as the message is over MaxNote bytes.
	SteerTooLong = "too_long"
	// SteerNotSupported: no note, as the agent's harness takes none: own
	// replay does not continue it (agy today), or it has no model (shell).
	SteerNotSupported = "not_supported"
	// SteerFull: no note, as the session has MaxNotes notes waiting.
	SteerFull = "notes_full"
)

// Who sent a note's message (Note.From's Kind), as the record's event.By
// words them (a test holds them equal): the queue does not use the record's
// package, so the folder side, which uses the queue's types, never does.
const (
	SenderPerson   = "person"
	SenderAgent    = "agent"
	SenderAgentBus = "agentbus"
)

// ReasonDelivered: a message's job ended without running, because a running
// turn of its session was given it as a note (Result.DeliveredTo). Internal:
// such a job is hidden (Job.Hidden), so its end state is never shown.
const ReasonDelivered = "delivered"

// A message's job is internal while its note is offered (his decision,
// 2026-12-08 12:35, after A2A: a message that refines a running task never
// makes a second task). It becomes a turn only when a runner takes it, as
// the working turn ended before it took the note. Until then, and for good
// if it never is (a turn was given the note, or it was withdrawn: a stop, its
// session's end), no turn view shows it: not the turn list, not GET
// /api/v0/turns/{id}, not the record (no turn.ended), and it is never a
// session's latest turn (LatestTurns), whose state the session shows. GET
// /api/v0/sessions/{id}/messages/{message} says where the message is.
//
// hidden is that test for the jobs row named by alias, true for a hidden job.
func hidden(alias string) string {
	return `(` + alias + `.kind = '` + KindTurn + `' AND COALESCE(json_extract(` + alias + `.links, '$.steer'), '') = '` + SteerOffered +
		`' AND NOT EXISTS (SELECT 1 FROM attempts ha WHERE ha.job = ` + alias + `.id))`
}

// hiddenSQL is hidden for the jobs table read by its own name.
var hiddenSQL = hidden("jobs")

// Hidden says no turn view shows j (hidden).
func (j Job) Hidden() bool {
	return j.Kind == KindTurn && j.Links.Steer == SteerOffered && !j.Taken
}

// Message states (GET /api/v0/sessions/{id}/messages/{message}).
const (
	// MessagePending: offered as a note, and neither given nor run yet.
	MessagePending = "pending"
	// MessageDelivered: a running turn was given it as a note.
	MessageDelivered = "delivered"
	// MessageTurn: it is, or was, a turn of its own.
	MessageTurn = "turn"
	// MessageWithdrawn: it ended neither given nor run: the person withdrew
	// it (DELETE on the message, or a stop of its turn id), or its session
	// ended first.
	MessageWithdrawn = "withdrawn"
)

// MessageState is where the message j carries is: a turn of its own, given
// to a running turn as a note (and to which), or offered and waiting.
func MessageState(j Job) (state, deliveredTo string) {
	switch {
	case j.Kind == KindTurn && j.Reason == ReasonDelivered:
		res, _ := ReadResult(j.Result)
		return MessageDelivered, res.DeliveredTo
	case j.Hidden() && j.Ended != nil:
		return MessageWithdrawn, ""
	case j.Hidden():
		return MessagePending, ""
	}
	return MessageTurn, ""
}

// JobByMessage reads the turn job of team that carries the message with
// this id, or ErrNotFound. A retry keeps its message's id: the newest job
// is the one that answers for it.
func (q *Queue) JobByMessage(team string, id ids.MessageID) (Job, error) {
	j, err := scanJob(q.db.QueryRow(`SELECT `+jobCols+` FROM jobs WHERE team = ? AND kind = ? AND json_extract(links, '$.message') = ?
		ORDER BY rowid DESC LIMIT 1`, team, KindTurn, string(id)))
	if errors.Is(err, sql.ErrNoRows) {
		return j, ErrNotFound
	}
	if err != nil {
		return j, fmt.Errorf("queue: read job: %w", err)
	}
	return j, nil
}

// pendingNote is the one rule of a waiting note, in SQL, for a note of alias
// n: no turn was given it, and it names no job, or its job is still queued.
// sameAgent, when not empty, is a further test on that job (nj).
func pendingNote(n, sameAgent string) string {
	if sameAgent != "" {
		sameAgent = ` AND ` + sameAgent
	}
	return `(` + n + `.delivered IS NULL AND (` + n + `.job IS NULL OR EXISTS (SELECT 1 FROM jobs nj
		WHERE nj.id = ` + n + `.job AND nj.team = ` + n + `.team AND nj.state = '` + Queued + `'` + sameAgent + `)))`
}

// sameAgentSQL is the first test a message's job nj passes to be given to a
// running turn: the same saved agent and harness. Its two arguments are the
// running job's.
const sameAgentSQL = `COALESCE(json_extract(nj.spec, '$.agent_id'), '') = ? AND COALESCE(json_extract(nj.spec, '$.agent'), '') = ?`

// givenSQL is the whole test a message's job nj passes to be given to a
// running turn: sameAgentSQL, and no barrier of its workspace's lane before
// it (barriersBefore). A barrier still queued waits behind the running turn,
// so a message made after it would pass it as a note: the turn before a
// discard would act on a message sent after the discard, which then drops
// that work. Such a message waits for the barrier, as its turn does, and
// runs after it.
//
// A note of alias n that the turn already holds a claim on stays its to
// give, whatever has come due since (a put-away made before the message):
// the claim was made while no barrier stood before the message, and a call
// the vendor refused may carry the note again. Refusing the turn its own
// claim would have its runner drop a note control still counts as claimed.
// Only a note sent with a key revoked since is refused so (revokedClaim), and
// a turn that then ends with no finish counts it delivered.
// Its three arguments are the running job's agent, harness and turn.
func givenSQL(now int64) string {
	return sameAgentSQL + ` AND (n.claimed = ? OR ` + barriersBefore("nj", now) + ` = 0)`
}

// noteText is text as a note keeps it, and whether it can be one.
func noteText(text string) (string, bool) {
	text = strings.TrimSpace(text)
	return text, text != "" && len(text) <= MaxNote && utf8.ValidString(text) && !strings.ContainsRune(text, 0)
}

// waitingNotes counts the session's waiting notes (pendingNote).
func waitingNotes(tx *sql.Tx, team, session string) (int, error) {
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM notes n WHERE n.team = ? AND n.session = ? AND `+pendingNote("n", ""),
		team, session).Scan(&n); err != nil {
		return 0, fmt.Errorf("queue: read notes: %w", err)
	}
	return n, nil
}

// addSteer, in the write that makes turn job id of session, writes its note
// when the session has a turn job not yet ended, and says what became of it
// (the Steer* words), or "" for a session with none.
func addSteer(tx *sql.Tx, team, session, turn, id string, spec Spec, links Links, now int64) (string, error) {
	var busy bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM jobs WHERE team = ? AND session = ? AND kind = ? AND ended IS NULL AND id != ?)`,
		team, session, KindTurn, id).Scan(&busy); err != nil {
		return "", fmt.Errorf("queue: read session: %w", err)
	}
	if !busy {
		return "", nil
	}
	h, ok := harness.Get(spec.Harness)
	if !ok || h.Info().Replay == "" || h.Info().NoModel {
		return SteerNotSupported, nil
	}
	text, ok := noteText(spec.Prompt)
	if !ok {
		return SteerTooLong, nil
	}
	waiting, err := waitingNotes(tx, team, session)
	if err != nil {
		return "", err
	}
	if waiting >= MaxNotes {
		return SteerFull, nil
	}
	from, err := senderOf(tx, team, links)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(from)
	if err != nil {
		return "", fmt.Errorf("queue: write note: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO notes(team, session, turn, text, created, job, message, sender) VALUES(?,?,?,?,?,?,?,?)`,
		team, session, turn, text, now, id, string(links.Message), string(b)); err != nil {
		return "", fmt.Errorf("queue: write note: %w", err)
	}
	return SteerOffered, nil
}

// senderOf is who sent a message with links, as its note names it: AgentBus
// for a delivered result, the asking turn and its agent for an agent's
// message, else the person. Read from what control set, never from a body.
func senderOf(tx *sql.Tx, team string, links Links) (By, error) {
	switch {
	case links.ResultOf != nil:
		return By{Kind: SenderAgentBus}, nil
	case links.Chain != nil && links.Chain.By != "":
		b := By{Kind: SenderAgent, Session: links.Chain.BySession, Turn: links.Chain.By}
		var session, agent string
		err := tx.QueryRow(`SELECT COALESCE(session, ''), COALESCE(json_extract(spec, '$.agent_id'), '') FROM jobs
			WHERE team = ? AND turn = ? AND kind = ? LIMIT 1`, team, links.Chain.By, KindTurn).Scan(&session, &agent)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return By{}, fmt.Errorf("queue: read the asking turn: %w", err)
		}
		if b.Session == "" {
			b.Session = session
		}
		b.Agent = ids.AgentID(agent)
		return b, nil
	}
	return By{Kind: SenderPerson}, nil
}

// AddNote attaches a note to the turn of team with this id, a turn job's.
// Its session's running turn is given it at its next main-thread model call.
// A turn that has ended passes it on to its session's next turn.
func (q *Queue) AddNote(team, turn, text string) (Note, error) {
	text, ok := noteText(text)
	if !ok {
		return Note{}, ErrNoteInvalid
	}
	var n Note
	err := q.tx(func(tx *sql.Tx) error {
		var session string
		err := tx.QueryRow(`SELECT COALESCE(session, '') FROM jobs WHERE turn = ? AND team = ? AND kind = ?`,
			turn, team, KindTurn).Scan(&session)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && session == "") {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("queue: read job: %w", err)
		}
		waiting, err := waitingNotes(tx, team, session)
		if err != nil {
			return err
		}
		if waiting >= MaxNotes {
			return ErrNotesFull
		}
		res, err := tx.Exec(`INSERT INTO notes(team, session, turn, text, created) VALUES(?,?,?,?,?)`,
			team, session, turn, text, nanos(q.now()))
		if err != nil {
			return fmt.Errorf("queue: write note: %w", err)
		}
		id, err := res.LastInsertId()
		if err != nil {
			return fmt.Errorf("queue: write note: %w", err)
		}
		n = Note{ID: id, Text: text}
		return nil
	})
	return n, err
}

// revokedNote says whether the waiting note id of team, a message's, belongs
// to a revoked key's tree, and if so ends its job: cancelled, reason revoked
// (revokedJob). It looks only at a note no turn has claimed, whose job is
// still queued, so a note the working turn holds, or a job a runner took, is
// left as it is. A note of AgentBus's own has no job and is never revoked.
func revokedNote(tx *sql.Tx, team string, id int64, now time.Time) (bool, error) {
	var job string
	err := tx.QueryRow(`SELECT n.job FROM notes n JOIN jobs nj ON nj.id = n.job AND nj.team = n.team
		WHERE n.id = ? AND n.team = ? AND n.delivered IS NULL AND n.claimed IS NULL AND nj.state = ?`,
		id, team, Queued).Scan(&job)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("queue: read note: %w", err)
	}
	return revokedJob(tx, team, job, now)
}

// revokedClaim says whether turn holds a claim on note id of team, a
// message's note not yet delivered, whose key was revoked since
// (revokedTree). The turn is then not offered it and does not claim it
// again, so no call it makes from then on carries it. The runner asks for a
// note it holds again only while no call that carried it was accepted: a
// refused call gives it back (runner, returnNotes). The claim stays, for a
// call already under way with it, and the turn's end settles it
// (settleClaims): a finish names it delivered when an accepted call carried
// it, and releases it otherwise, and the message then ends cancelled,
// reason revoked (revokedNote). A turn that ends with no finish counts it
// delivered, as it does every claim it held: control cannot tell then
// whether a call carried it.
func revokedClaim(tx *sql.Tx, team, turn string, id int64) (bool, error) {
	var job string
	err := tx.QueryRow(`SELECT n.job FROM notes n JOIN jobs nj ON nj.id = n.job AND nj.team = n.team
		WHERE n.id = ? AND n.team = ? AND n.claimed = ? AND n.delivered IS NULL`, id, team, turn).Scan(&job)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("queue: read note: %w", err)
	}
	return revokedTree(tx, team, job)
}

// pendingNotes are the waiting notes (pendingNote) of a turn job's session,
// oldest first, that the job's turn may be given now: AgentBus's own, and
// the messages for its own agent that no barrier stands before (givenSQL).
// Any other job has none.
func pendingNotes(tx *sql.Tx, j Job, now int64) ([]Note, error) {
	if j.Kind != KindTurn || j.Session == "" {
		return nil, nil
	}
	return readNotes(tx, `n.team = ? AND n.session = ? AND `+pendingNote("n", givenSQL(now)),
		j.Team, j.Session, string(j.Spec.AgentID), j.Spec.Harness, j.Turn)
}

// readNotes reads the notes where says, oldest first.
func readNotes(tx *sql.Tx, where string, args ...any) ([]Note, error) {
	rows, err := tx.Query(`SELECT n.id, n.text, COALESCE(n.sender, ''), COALESCE(n.message, '')
		FROM notes n WHERE `+where+` ORDER BY n.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("queue: read notes: %w", err)
	}
	defer rows.Close()
	var out []Note
	for rows.Next() {
		var n Note
		var from, msg string
		if err := rows.Scan(&n.ID, &n.Text, &from, &msg); err != nil {
			return nil, fmt.Errorf("queue: read notes: %w", err)
		}
		if from != "" {
			n.From = &By{}
			if err := json.Unmarshal([]byte(from), n.From); err != nil {
				return nil, fmt.Errorf("queue: read notes: %w", err)
			}
		}
		n.Message = ids.MessageID(msg)
		out = append(out, n)
	}
	return out, rows.Err()
}

// NotesDelivered marks the notes named delivered to turn, a turn of session:
// its record holds them as given (context.added). A note of another session,
// or one already marked, is left as it is. The job of a message among them
// that is still queued ends (deliverNotes).
func (q *Queue) NotesDelivered(team, session, turn string, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	return q.tx(func(tx *sql.Tx) error { return deliverNotes(tx, team, session, turn, ids, nanos(q.now())) })
}

// deliverNotes marks the notes named delivered to turn, a turn of session,
// and ends the job of each message among them that is still queued:
// cancelled, reason delivered, its result naming turn. A note is marked even
// when its job is no longer queued, since the turn was given it. Its job then
// ran as well, which only a turn whose end did not name the note allows: a
// runner lost mid-turn, whose job control ended without a finish.
func deliverNotes(tx *sql.Tx, team, session, turn string, ids []int64, now int64) error {
	result, err := json.Marshal(Result{Session: session, DeliveredTo: turn})
	if err != nil {
		return err
	}
	for _, id := range ids {
		if id <= 0 {
			continue // a note the runner gave itself: never control's
		}
		var job sql.NullString
		err := tx.QueryRow(`UPDATE notes SET delivered = ? WHERE id = ? AND team = ? AND session = ? AND delivered IS NULL RETURNING job`,
			turn, id, team, session).Scan(&job)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("queue: write note: %w", err)
		}
		if !job.Valid {
			continue
		}
		if _, err := tx.Exec(`UPDATE jobs SET state = ?, reason = ?, result = ?, updated = ?, ended = ? WHERE id = ? AND team = ? AND state = ?`,
			Cancelled, ReasonDelivered, string(result), now, now, job.String, team, Queued); err != nil {
			return fmt.Errorf("queue: write job: %w", err)
		}
	}
	return nil
}

// AttemptNotes are the notes the current attempt's turn may be given and has
// not been (pendingNotes), for its start and heartbeat answers. messages
// false leaves out messages' notes: a runner of a protocol before 13 neither
// claims them nor names their sender (Codex review t_fce357b6dda49306, P2).
// A message's note whose key was revoked is not offered: its job ends
// cancelled, reason revoked (revokedNote). Nor is one the turn holds a claim
// on, whose job waits for the turn's end (revokedClaim).
func (q *Queue) AttemptNotes(runnerID, attemptID string, number int, messages bool) ([]Note, error) {
	var out []Note
	err := q.tx(func(tx *sql.Tx) error {
		now := q.txNow()
		_, j, err := current(tx, now, runnerID, attemptID, number)
		if err != nil {
			return err
		}
		all, err := pendingNotes(tx, j, nanos(now))
		if err != nil {
			return err
		}
		for _, n := range all {
			if n.Message == "" {
				out = append(out, n)
				continue
			}
			if !messages {
				continue
			}
			if revoked, err := revokedNote(tx, j.Team, n.ID, now); err != nil {
				return err
			} else if revoked {
				continue
			}
			if revoked, err := revokedClaim(tx, j.Team, j.Turn, n.ID); err != nil {
				return err
			} else if !revoked {
				out = append(out, n)
			}
		}
		return nil
	})
	return out, err
}

// ErrClaimed: the message's note is with a working turn (claimed), which may
// have given it to its model; it cannot be withdrawn. Its turn's end settles
// it: delivered, or released to run as a turn.
var ErrClaimed = errors.New("queue: the message's note is being given to the working turn")

// ClaimNotes claims, for the current attempt's turn, the notes named that
// carry a message, before any call carries them, and says which it holds: a
// note its turn may be given (pendingNotes), or one it claimed before whose
// key is live. A note of AgentBus's own needs no claim. The runner gives
// only the notes claimed, and drops the rest: their message was cancelled,
// runs as a turn of its own, or waits behind a barrier of its workspace (a
// put-away that came due ends kept at the next take, and the note is offered
// again), or was sent with a key revoked since. A note whose key was revoked
// is not claimed: its job ends cancelled, reason revoked (revokedNote), or,
// when this turn claimed it before, waits for the turn's end (revokedClaim).
func (q *Queue) ClaimNotes(runnerID, attemptID string, number int, ids []int64) ([]int64, error) {
	var out []int64
	err := q.tx(func(tx *sql.Tx) error {
		now := q.txNow()
		_, j, err := current(tx, now, runnerID, attemptID, number)
		if err != nil {
			return err
		}
		if j.Kind != KindTurn || j.Session == "" || j.Turn == "" {
			return nil
		}
		for _, id := range ids {
			if revoked, err := revokedNote(tx, j.Team, id, now); err != nil {
				return err
			} else if revoked {
				continue
			}
			if revoked, err := revokedClaim(tx, j.Team, j.Turn, id); err != nil {
				return err
			} else if revoked {
				continue
			}
			var got int64
			err := tx.QueryRow(`UPDATE notes AS n SET claimed = ? WHERE n.id = ? AND n.team = ? AND n.session = ? AND n.job IS NOT NULL
				AND (n.claimed IS NULL OR n.claimed = ?) AND `+pendingNote("n", givenSQL(nanos(now)))+` RETURNING id`,
				j.Turn, id, j.Team, j.Session, j.Turn, string(j.Spec.AgentID), j.Spec.Harness, j.Turn).Scan(&got)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return fmt.Errorf("queue: claim note: %w", err)
			}
			out = append(out, got)
		}
		return nil
	})
	return out, err
}

// settleClaims, as turn j ends, settles the claims its finish did not name
// delivered: released when it finished (no call carrying the note was
// accepted; the message runs next), delivered when it ended with no finish
// (lost), which cannot say.
func settleClaims(tx *sql.Tx, j Job, finished bool, now int64) error {
	if j.Kind != KindTurn || j.Session == "" || j.Turn == "" {
		return nil
	}
	if finished {
		if _, err := tx.Exec(`UPDATE notes SET claimed = NULL WHERE team = ? AND session = ? AND claimed = ? AND delivered IS NULL`,
			j.Team, j.Session, j.Turn); err != nil {
			return fmt.Errorf("queue: release notes: %w", err)
		}
		return nil
	}
	rows, err := tx.Query(`SELECT id FROM notes WHERE team = ? AND session = ? AND claimed = ? AND delivered IS NULL`, j.Team, j.Session, j.Turn)
	if err != nil {
		return fmt.Errorf("queue: read notes: %w", err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return fmt.Errorf("queue: read notes: %w", err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	return deliverNotes(tx, j.Team, j.Session, j.Turn, ids, now)
}

// PendingNotes are every waiting note of session (pendingNote), for any
// agent, oldest first.
func (q *Queue) PendingNotes(team, session string) ([]Note, error) {
	var out []Note
	err := q.tx(func(tx *sql.Tx) error {
		var err error
		out, err = readNotes(tx, `n.team = ? AND n.session = ? AND `+pendingNote("n", ""), team, session)
		return err
	})
	return out, err
}
