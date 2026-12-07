package queue

// A session's status is the queue's: control's queue is the one owner of how
// each request of a session stands (0.6.14, replacing a status the record
// settled from its own order of events, which three Codex reviews in a row
// found wrong: a started turn's end reaches the record late, through the
// runner's push, while control writes a never-started one's at once).
//
// The rule, in four parts:
//
//   - Numbers. A runner taking a job gives it a start number, and the job
//     ending gives it an end number, each in the transaction that does it
//     (triggers on jobs, caps.go statusNumbers). A session's status is worked
//     out from those numbers and the queue's rows only (settle), never from
//     the record's order. A turn the queue has no job of (one from a
//     terminal) counts for nothing.
//   - Read, never told. The status reads each of its inputs from a position
//     it saves in the same transaction as what it applied (status_read), as
//     a JetStream durable consumer keeps its ack floor and Temporal writes
//     mutable state with its tasks in one write. The numbers: before every
//     commit, each session with a start or end number past the position
//     settles, and the position moves (settleJobs). The record's
//     approval.requested and approval.decided: read past their position,
//     each page applied with its new position in one transaction
//     (ReadApprovals). A restart or an upgrade reads on from the position,
//     so no fact told once can be missed: Open catches up on every job, and
//     the tick on every approval. The record's own signal (store.OnStored)
//     only says "read now".
//   - An outbox. Each change is a row of status_changes, committed with the
//     queue row that made it. Its session.status_changed goes to the record
//     after the commit, drained in change order (DrainStatuses). Nothing
//     writes to the record inside a queue transaction, so no lock is held
//     across both stores.
//   - Delivery. An asker's ons read status_changes, the queue's own log, in
//     change order, one asker at a time, from each on's own position
//     (status_cursor, deliverStatuses). A status is settled in the
//     transaction that gives its turn's end number, so settled statuses reach
//     each asker in end order.
//
// This is the transactional outbox, with the order a sequence the owner
// gives, as Kafka gives offsets and Postgres an LSN: never a clock, never the
// order in which another store happened to receive events.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// The status words, as the record writes them (event.SessionStatus; a test
// holds them equal).
const (
	statusWorking            = "working"
	statusWaitingForApproval = "waiting-for-approval"
	statusAnswered           = "answered"
	statusInputRequired      = "input-required"
	statusFailed             = "failed"
	statusRejected           = "rejected"
	statusStopped            = "stopped"
)

// finalStatus says status ends a request (event.SessionStatus.Final).
func finalStatus(status string) bool {
	return status != "" && status != statusWorking && status != statusWaitingForApproval
}

// SettableStatus says an agent or the person may set status: every status
// but waiting-for-approval and stopped, which are AgentBus's own.
func SettableStatus(status string) bool {
	switch status {
	case statusWorking, statusAnswered, statusInputRequired, statusFailed, statusRejected:
		return true
	}
	return false
}

// SessionStatus is a session's status as the queue holds it: its word, the
// turn it is tied to, who set it (nil: AgentBus), whether it is the quiet
// notice (Unanswered), and N, its change number, which a write names to say
// what it read (SetStatus). All zero before the session's first.
type SessionStatus struct {
	Status     string
	Turn       string
	By         *By
	Unanswered bool
	N          int64
}

// StatusChange is one change of a session's status, as the queue logged it:
// the record's session.status_changed is made from it (StatusRecorder).
type StatusChange struct {
	N          int64
	Team       string
	Session    string
	Turn       string
	Status     string
	By         *By
	Unanswered bool
	Time       time.Time
	// Job is the turn's job, when the queue holds one: the record stamps the
	// change with the turn's agent and origin from it, as it does every
	// event a runner sends of the turn, since the change can reach the
	// record before any of them.
	Job *Job
}

// StatusRecorder is control's record, as the status outbox writes to it and
// the status reads its approvals from. The queue imports nothing of the
// record: control wires its store in (jobs.StatusRecordOf).
type StatusRecorder interface {
	// RecordStatus stores c as a session.status_changed, once: a change
	// recorded before stores nothing.
	RecordStatus(c StatusChange) error
	// HoldsSession says the record holds an event of session.
	HoldsSession(session string) (bool, error)
	// Approvals reads the record's approval.requested and approval.decided
	// with seq after after, in seq order, at most limit.
	Approvals(after int64, limit int) ([]ApprovalEvent, error)
}

// ApprovalEvent is an approval.requested (Decided false) or approval.decided
// of control's record: its seq, its turn and the approval's id.
type ApprovalEvent struct {
	Seq      int64
	Turn     string
	Approval string
	Decided  bool
}

// ErrStatusMoved: the session's status is no longer the one the write named
// (SetStatus).
var ErrStatusMoved = errors.New("queue: the session's status changed since it was read")

// AnyStatus is SetStatus's expected for a write that names no version.
const AnyStatus int64 = -1

// statusState is the queue's status machinery: the record it drains to, and
// a signal for the drain.
type statusState struct {
	rec     StatusRecorder
	drainMu sync.Mutex
	// readMu: one read of the record's approvals at a time (ReadApprovals).
	readMu sync.Mutex
	wake   chan struct{}
	// logged: a transaction logged a change; q.tx signals the drain after
	// it commits.
	logged atomic.Bool
	// awaitAfter: where settleAwaited's next page starts.
	awaitAfter string
}

// UseStatusRecord sets control's record as where status changes are drained
// to. Only control calls it; a runner's queue has none. Call it before the
// queue is used.
func (q *Queue) UseStatusRecord(rec StatusRecorder) {
	q.status.rec = rec
	q.status.wake = make(chan struct{}, 1)
}

// StatusWritten returns a channel that is signalled after a commit that
// logged a status change, for a loop that calls DrainStatuses.
func (q *Queue) StatusWritten() <-chan struct{} { return q.status.wake }

// signalStatus wakes the drain loop, if any.
func (q *Queue) signalStatus() {
	if q.status.wake == nil {
		return
	}
	select {
	case q.status.wake <- struct{}{}:
	default:
	}
}

// DrainStatuses records each logged status change not yet recorded, in
// change order, and marks it recorded. It runs outside any queue
// transaction: the record is written with no queue lock held. A change of a
// session no turn of which started, and that the record does not hold (a turn
// refused before its session existed), is marked and not recorded, so it
// makes no session appear; its askers still hear it (deliverStatuses). Safe
// to call at any time: one drain runs at a time, and a change recorded twice
// is stored once.
func (q *Queue) DrainStatuses() error {
	rec := q.status.rec
	if rec == nil {
		return nil
	}
	q.status.drainMu.Lock()
	defer q.status.drainMu.Unlock()
	for {
		rows, err := q.db.Query(`SELECT n, team, session, turn, status, COALESCE(by, ''), unanswered, time FROM status_changes
			WHERE recorded = 0 ORDER BY n LIMIT ?`, recordPage)
		if err != nil {
			return fmt.Errorf("queue: read status changes: %w", err)
		}
		var list []StatusChange
		for rows.Next() {
			var c StatusChange
			var by string
			var at int64
			if err := rows.Scan(&c.N, &c.Team, &c.Session, &c.Turn, &c.Status, &by, &c.Unanswered, &at); err != nil {
				rows.Close()
				return fmt.Errorf("queue: read status changes: %w", err)
			}
			c.By, c.Time = byOf(by), time.Unix(0, at).UTC()
			list = append(list, c)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("queue: read status changes: %w", err)
		}
		if len(list) == 0 {
			return nil
		}
		for _, c := range list {
			if c.Turn != "" {
				switch j, err := q.JobByTurn(c.Team, c.Turn); {
				case err == nil:
					c.Job = &j
				case !errors.Is(err, ErrNotFound):
					return err
				}
			}
			keep, err := q.recordable(rec, c)
			if err != nil {
				return err
			}
			if keep {
				if err := rec.RecordStatus(c); err != nil {
					return err
				}
			}
			if _, err := q.db.Exec(`UPDATE status_changes SET recorded = 1 WHERE n = ?`, c.N); err != nil {
				return fmt.Errorf("queue: mark a status recorded: %w", err)
			}
		}
	}
}

// recordable says change c goes to the record: its session had a turn start,
// or the record holds it already.
func (q *Queue) recordable(rec StatusRecorder, c StatusChange) (bool, error) {
	var started bool
	if err := q.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM jobs WHERE team = ? AND session = ? AND kind = ? AND start_seq IS NOT NULL)`,
		c.Team, c.Session, KindTurn).Scan(&started); err != nil {
		return false, fmt.Errorf("queue: read jobs: %w", err)
	}
	if started {
		return true, nil
	}
	return rec.HoldsSession(c.Session)
}

// byOf reads a status's by column.
func byOf(s string) *By {
	if s == "" {
		return nil
	}
	var b By
	if json.Unmarshal([]byte(s), &b) != nil || b.Kind == "" {
		return nil
	}
	return &b
}

// SessionStatus is session's status now: zero before its first.
func (q *Queue) SessionStatus(team, session string) (SessionStatus, error) {
	return sessionStatus(q.db, team, session)
}

// sessionStatusesSQL reads the status of each session a JSON array names,
// in one search of session_status's key per session
// (TestSessionStatusesUsesItsKey).
const sessionStatusesSQL = `SELECT session, n, status, turn FROM session_status
	WHERE team = ? AND session IN (SELECT value FROM json_each(?))`

// SessionStatuses is the status now of each of sessions that has one, keyed
// by session, in one read however many it names: a page of sessions is
// shown with its statuses without one read per row. By and Unanswered are
// left zero; SessionStatus reads them.
func (q *Queue) SessionStatuses(team string, sessions []string) (map[string]SessionStatus, error) {
	out := map[string]SessionStatus{}
	if len(sessions) == 0 {
		return out, nil
	}
	names, err := json.Marshal(sessions)
	if err != nil {
		return nil, fmt.Errorf("queue: read statuses: %w", err)
	}
	rows, err := q.db.Query(sessionStatusesSQL, team, string(names))
	if err != nil {
		return nil, fmt.Errorf("queue: read statuses: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var s SessionStatus
		if err := rows.Scan(&id, &s.N, &s.Status, &s.Turn); err != nil {
			return nil, fmt.Errorf("queue: read statuses: %w", err)
		}
		out[id] = s
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("queue: read statuses: %w", err)
	}
	return out, nil
}

// sessionStatus is SessionStatus read through db.
func sessionStatus(db reader, team, session string) (SessionStatus, error) {
	var s SessionStatus
	var by string
	err := db.QueryRow(`SELECT s.n, s.status, s.turn, COALESCE(c.by, ''), COALESCE(c.unanswered, 0) FROM session_status s
		LEFT JOIN status_changes c ON c.n = s.n WHERE s.team = ? AND s.session = ?`, team, session).
		Scan(&s.N, &s.Status, &s.Turn, &by, &s.Unanswered)
	if errors.Is(err, sql.ErrNoRows) {
		return SessionStatus{}, nil
	}
	if err != nil {
		return s, fmt.Errorf("queue: read status: %w", err)
	}
	s.By = byOf(by)
	return s, nil
}

// setStatusIn logs session's status as status, tied to turn, set by by (nil:
// AgentBus), unless it is that already for that turn. It says whether it
// changed.
func (q *Queue) setStatusIn(tx *sql.Tx, team, session, turn, status string, by *By, unanswered bool) (SessionStatus, bool, error) {
	cur, err := sessionStatus(tx, team, session)
	if err != nil {
		return cur, false, err
	}
	// A repeat changes nothing. AgentBus's own write repeats on status and
	// turn; one an agent or the person sends repeats only the same author's
	// word, so an explicit status replaces AgentBus's quiet one of the same
	// word (CodeRabbit on 0.6.14 part B).
	if cur.N != 0 && cur.Status == status && cur.Turn == turn &&
		(by == nil || (cur.By != nil && *cur.By == *by && !cur.Unanswered)) {
		return cur, false, nil
	}
	var bj any
	if by != nil {
		b, err := json.Marshal(by)
		if err != nil {
			return cur, false, fmt.Errorf("queue: write status: %w", err)
		}
		bj = string(b)
	}
	res, err := tx.Exec(`INSERT INTO status_changes(team, session, turn, status, by, unanswered, time) VALUES(?,?,?,?,?,?,?)`,
		team, session, turn, status, bj, unanswered, nanos(q.now()))
	if err != nil {
		return cur, false, fmt.Errorf("queue: write status: %w", err)
	}
	n, err := res.LastInsertId()
	if err != nil {
		return cur, false, fmt.Errorf("queue: write status: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO session_status(team, session, n, status, turn) VALUES(?,?,?,?,?)
		ON CONFLICT(team, session) DO UPDATE SET n = excluded.n, status = excluded.status, turn = excluded.turn`,
		team, session, n, status, turn); err != nil {
		return cur, false, fmt.Errorf("queue: write status: %w", err)
	}
	q.status.logged.Store(true)
	return SessionStatus{N: n, Status: status, Turn: turn, By: by, Unanswered: unanswered}, true, nil
}

// Where the status reads from (status_read).
const (
	readStart     = "start"
	readEnd       = "end"
	readApprovals = "approvals"
)

// readPos is source's saved position, and whether one is saved.
func readPos(db reader, source string) (int64, bool, error) {
	var pos int64
	switch err := db.QueryRow(`SELECT pos FROM status_read WHERE source = ?`, source).Scan(&pos); {
	case errors.Is(err, sql.ErrNoRows):
		return 0, false, nil
	case err != nil:
		return 0, false, fmt.Errorf("queue: read the status position: %w", err)
	}
	return pos, true, nil
}

// savePos saves source's position as pos, in tx.
func savePos(tx *sql.Tx, source string, pos int64) error {
	if _, err := tx.Exec(`INSERT INTO status_read(source, pos) VALUES(?,?)
		ON CONFLICT(source) DO UPDATE SET pos = excluded.pos`, source, pos); err != nil {
		return fmt.Errorf("queue: save the status position: %w", err)
	}
	return nil
}

// settleJobs reads the jobs' start and end numbers past the status's saved
// positions: it settles each session a turn job of which has one, and saves
// the positions at the highest numbers, in tx. q.tx runs it before every
// commit, so a number given in a transaction is settled in it; one given
// where no status read (an upgrade's, an older build's) is settled by the
// first transaction after, which Open runs.
//
// A queue with no positions saved is new or from before 0.6.14. Its ons over
// a session start reading statuses here (asksFromHere).
func (q *Queue) settleJobs(tx *sql.Tx) error {
	// One read, as it runs before every commit: the positions and the
	// highest numbers, each by its index.
	var start, end sql.NullInt64
	var maxStart, maxEnd int64
	if err := tx.QueryRow(`SELECT (SELECT pos FROM status_read WHERE source = ?), (SELECT pos FROM status_read WHERE source = ?),
		(`+maxStartSQL+`), (`+maxEndSQL+`)`, readStart, readEnd).
		Scan(&start, &end, &maxStart, &maxEnd); err != nil {
		return fmt.Errorf("queue: read the status position: %w", err)
	}
	first := !start.Valid || !end.Valid
	if !first && maxStart <= start.Int64 && maxEnd <= end.Int64 {
		return nil
	}
	// In end order, so the status changes, and the notices that follow
	// them, keep the order the turns ended in (CodeRabbit on 0.6.14 part B:
	// an upgrade settled them in session order).
	rows, err := tx.Query(`SELECT team, session FROM (
		SELECT team, session, 0 AS e FROM jobs WHERE start_seq > ?1 AND kind = ?3 AND COALESCE(session, '') != ''
		UNION ALL SELECT team, session, end_seq FROM jobs WHERE end_seq > ?2 AND kind = ?3 AND COALESCE(session, '') != '')
		GROUP BY team, session ORDER BY MAX(e), team, session`, start.Int64, end.Int64, KindTurn)
	if err != nil {
		return fmt.Errorf("queue: read sessions to settle: %w", err)
	}
	type ts struct{ team, session string }
	var list []ts
	for rows.Next() {
		var s ts
		if err := rows.Scan(&s.team, &s.session); err != nil {
			rows.Close()
			return fmt.Errorf("queue: read sessions to settle: %w", err)
		}
		list = append(list, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("queue: read sessions to settle: %w", err)
	}
	var before int64
	if first {
		if err := tx.QueryRow(`SELECT COALESCE(MAX(n), 0) FROM status_changes`).Scan(&before); err != nil {
			return fmt.Errorf("queue: read status changes: %w", err)
		}
	}
	for _, s := range list {
		if err := q.settle(tx, s.team, s.session); err != nil {
			return err
		}
	}
	if first {
		if err := asksFromHere(tx, before); err != nil {
			return err
		}
	}
	if err := savePos(tx, readStart, max(start.Int64, maxStart)); err != nil {
		return err
	}
	return savePos(tx, readEnd, max(end.Int64, maxEnd))
}

// asksFromHere gives each on over a session from before 0.6.14 (no
// status_cursor) its position in the status log, in the transaction of the
// status's first read, which logged the changes after before. A done on that
// still owed its asker a result then (one held, or an ended turn of its
// session it had not read) reads from before them, so it hears its session's
// settled status: 0.6.13 delivered a done on's result when its session went
// idle (releaseHeld), and the status is now how that is told (Codex review
// t_078486265064c3c3, P1). Any other on reads from after them: what they say
// it was told already, or was never its to hear.
func asksFromHere(tx *sql.Tx, before int64) error {
	if _, err := tx.Exec(`UPDATE ons SET status_cursor = CASE
		WHEN report = ?1 AND off IS NULL AND (held IS NOT NULL OR EXISTS (SELECT 1 FROM jobs j
			WHERE j.team = ons.team AND j.kind = ?2 AND j.session = json_extract(ons.filter, '$.session') AND j.ended IS NOT NULL
				AND COALESCE(j.turn, '') != '' AND NOT EXISTS (SELECT 1 FROM on_fires f WHERE f.on_id = ons.id AND f.key = j.turn)))
		THEN ?3 ELSE (SELECT COALESCE(MAX(n), 0) FROM status_changes) END
		WHERE status_cursor IS NULL AND subject = '' AND filter IS NOT NULL`, OnReportDone, KindTurn, before); err != nil {
		return fmt.Errorf("queue: start the ons' status positions: %w", err)
	}
	return nil
}

// statusJob is a turn job as settle reads it.
type statusJob struct {
	turn, state string
	ended       bool
	endSeq      int64 // its end number, 0 before it ends
	carries     bool  // a result or retry turn: it goes on with an earlier request
}

// settle writes, in tx, session's status as the queue's rows say it stands:
//
//   - The latest started turn job (highest start number) has not ended: it is
//     working, or waiting-for-approval while a call of it waits for a person.
//     A status its own agent or the person set for it stands. A result or
//     retry turn keeps a final status an agent or the person set for an
//     earlier turn: the request it answered stays answered, and the asker is
//     not told it again.
//   - Else the latest end (highest end number) settles it, and nothing else.
//     A request stopped or failed while queued got its end number then, and
//     counts by it like any other. So the status only moves forward: settle
//     never picks an end older than the one the status stands on, and says
//     so with errBackward if it would.
//     In order: a status set for that turn stands (a wait for approval it held
//     ends failed or stopped as the turn did); a final status an agent or the
//     person set for an earlier turn stands when the latest is a result or
//     retry turn; stopped; while the session still awaits work that will come
//     back into it (awaits), nothing yet, and the tick settles it again
//     (settleAwaited); failed; else the quiet input-required, unanswered.
//
// A session no turn job of which started or ended has no status from here.
func (q *Queue) settle(tx *sql.Tx, team, session string) error {
	cur, err := sessionStatus(tx, team, session)
	if err != nil {
		return err
	}
	keepsSet := func(j statusJob) bool {
		return j.carries && cur.Turn != j.turn && finalStatus(cur.Status) && cur.By != nil
	}
	latest, ok, err := statusJobOf(tx, `team = ? AND session = ? AND kind = ? AND start_seq IS NOT NULL ORDER BY start_seq DESC LIMIT 1`, team, session, KindTurn)
	if err != nil {
		return err
	}
	if ok && !latest.ended {
		if err := unawait(tx, team, session); err != nil {
			return err
		}
		// A final status set for this turn stands: an approval cannot
		// reopen an answer.
		if cur.Turn == latest.turn && finalStatus(cur.Status) {
			return nil
		}
		if keepsSet(latest) {
			return nil
		}
		status := statusWorking
		var open bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM approval_waits WHERE team = ? AND turn = ? AND decided = 0)`, team, latest.turn).Scan(&open); err != nil {
			return fmt.Errorf("queue: read approvals: %w", err)
		}
		if open {
			status = statusWaitingForApproval
		}
		_, _, err := q.setStatusIn(tx, team, session, latest.turn, status, nil, false)
		return err
	}
	end, ok, err := statusJobOf(tx, `team = ? AND session = ? AND kind = ? AND end_seq IS NOT NULL ORDER BY end_seq DESC LIMIT 1`, team, session, KindTurn)
	if err != nil || !ok {
		return err
	}
	if err := forward(tx, team, session, cur, end); err != nil {
		return err
	}
	status, unanswered := "", false
	switch {
	case cur.Turn == end.turn && cur.Status == statusWaitingForApproval && (end.state == TurnFailed || end.state == TurnStopped):
		status = end.state
	case cur.Turn == end.turn && finalStatus(cur.Status), keepsSet(end):
		// Settled already: no wait for awaited work is left to keep.
		return unawait(tx, team, session)
	case end.state == TurnStopped:
		status = statusStopped
	default:
		busy, err := awaits(tx, team, Job{Session: session, Turn: end.turn})
		if err != nil {
			return err
		}
		if busy {
			// The tick settles it again (settleAwaited).
			if _, err := tx.Exec(`INSERT INTO status_awaiting(team, session) VALUES(?,?) ON CONFLICT DO NOTHING`, team, session); err != nil {
				return fmt.Errorf("queue: write awaiting: %w", err)
			}
			return nil
		}
		if end.state == TurnFailed {
			status = statusFailed
		} else {
			status, unanswered = statusInputRequired, true
		}
	}
	if err := unawait(tx, team, session); err != nil {
		return err
	}
	_, _, err = q.setStatusIn(tx, team, session, end.turn, status, nil, unanswered)
	return err
}

// errBackward is settle refusing to move a session's status back to an
// older end. The query that picks the end cannot pick one, so this is a bug.
var errBackward = errors.New("queue: a session's status would move back to an older end")

// forward checks that end is no older than the end the status cur stands
// on, if its turn's job has ended and is still kept.
func forward(tx *sql.Tx, team, session string, cur SessionStatus, end statusJob) error {
	if cur.Turn == "" || cur.Turn == end.turn {
		return nil
	}
	var stands sql.NullInt64
	if err := tx.QueryRow(`SELECT end_seq FROM jobs WHERE team = ? AND session = ? AND kind = ? AND turn = ? AND end_seq IS NOT NULL`,
		team, session, KindTurn, cur.Turn).Scan(&stands); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("queue: read jobs: %w", err)
	}
	if stands.Valid && end.endSeq < stands.Int64 {
		return errBackward
	}
	return nil
}

// unawait ends session's wait for awaited work (status_awaiting).
func unawait(tx *sql.Tx, team, session string) error {
	if _, err := tx.Exec(`DELETE FROM status_awaiting WHERE team = ? AND session = ?`, team, session); err != nil {
		return fmt.Errorf("queue: write awaiting: %w", err)
	}
	return nil
}

// statusJobOf reads the one turn job where says, if any.
func statusJobOf(tx *sql.Tx, where string, args ...any) (statusJob, bool, error) {
	var j statusJob
	var ended sql.NullInt64
	err := tx.QueryRow(`SELECT COALESCE(turn, ''), state, ended, COALESCE(end_seq, 0),
		json_extract(links, '$.result_of') IS NOT NULL OR json_extract(links, '$.retry') IS NOT NULL
		FROM jobs WHERE `+where, args...).Scan(&j.turn, &j.state, &ended, &j.endSeq, &j.carries)
	if errors.Is(err, sql.ErrNoRows) {
		return j, false, nil
	}
	if err != nil {
		return j, false, fmt.Errorf("queue: read jobs: %w", err)
	}
	j.ended, j.state = ended.Valid, TurnState(j.state)
	return j, true, nil
}

// settleAwaited settles again each session whose latest end awaited work, as
// the tick runs: once nothing awaits (the work came back with no turn of the
// session: its delivery refused, its on removed), the end settles it. Each in
// its own queue transaction; the record is not touched.
func (q *Queue) settleAwaited(team string) error {
	// One page a tick, rotating: a page whose work is still out never keeps
	// the sessions after it from their turn (CodeRabbit on 0.6.14 part B).
	// The position is this queue's own work in progress, held under watchMu.
	rows, err := q.db.Query(`SELECT session FROM status_awaiting WHERE team = ? AND session > ? ORDER BY session LIMIT ?`,
		team, q.status.awaitAfter, recordPage)
	if err != nil {
		return fmt.Errorf("queue: read awaiting sessions: %w", err)
	}
	var list []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			rows.Close()
			return fmt.Errorf("queue: read awaiting sessions: %w", err)
		}
		list = append(list, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("queue: read awaiting sessions: %w", err)
	}
	if len(list) < recordPage {
		q.status.awaitAfter = "" // the end: the next tick starts again
	} else {
		q.status.awaitAfter = list[len(list)-1]
	}
	for _, s := range list {
		if err := q.tx(func(tx *sql.Tx) error { return q.settle(tx, team, s) }); err != nil {
			return err
		}
	}
	return nil
}

// SetStatus sets session's status as an agent or the person says (by), and
// says whether it changed. turn, when not "", is the agent's own turn: the
// status is tied to it, and refused (ErrSuperseded) once a later turn of the
// session has started, by the queue's start numbers; ErrNotFound when the
// queue has no job of it. "" ties it to the session's latest started turn,
// or to none before its first. expected is the change number the write was
// based on (0: the session had none), or AnyStatus; another is
// ErrStatusMoved. The check and the write are one queue transaction.
func (q *Queue) SetStatus(team, session, turn, status string, by *By, expected int64) (SessionStatus, bool, error) {
	var out SessionStatus
	var changed bool
	err := q.tx(func(tx *sql.Tx) error {
		cur, err := sessionStatus(tx, team, session)
		if err != nil {
			return err
		}
		if expected != AnyStatus && cur.N != expected {
			return ErrStatusMoved
		}
		latest, ok, err := statusJobOf(tx, `team = ? AND session = ? AND kind = ? AND start_seq IS NOT NULL ORDER BY start_seq DESC LIMIT 1`, team, session, KindTurn)
		if err != nil {
			return err
		}
		if turn != "" {
			var mine string
			switch err := tx.QueryRow(`SELECT COALESCE(session, '') FROM jobs WHERE team = ? AND turn = ? AND kind = ?`, team, turn, KindTurn).Scan(&mine); {
			case errors.Is(err, sql.ErrNoRows):
				return ErrNotFound
			case err != nil:
				return fmt.Errorf("queue: read job: %w", err)
			}
			if mine != session {
				return ErrNotFound
			}
			if ok && latest.turn != turn {
				return ErrSuperseded
			}
		} else if ok {
			turn = latest.turn
		}
		out, changed, err = q.setStatusIn(tx, team, session, turn, status, by, false)
		return err
	})
	return out, changed, err
}

// ErrSuperseded: a later turn of the turn's session has started.
var ErrSuperseded = errors.New("queue: a later turn of the session has started")

// ReadApprovals reads control's record's approval.requested and
// approval.decided past the status's saved position, and applies them: a call
// of a turn held for a person, or its answer. Each page is one transaction
// with the position it moves to, so a stop anywhere reads the page again and
// misses nothing (Codex review t_078486265064c3c3, P2: a stop between the
// record's commit and the queue's apply lost the approval). The tick calls
// it, and so does the record's signal that it stored one (jobs.ApprovalsTo),
// so a status changes at once. Safe to call at any time; a queue with no
// record reads nothing.
func (q *Queue) ReadApprovals() error {
	rec := q.status.rec
	if rec == nil {
		return nil
	}
	q.status.readMu.Lock()
	defer q.status.readMu.Unlock()
	for {
		pos, _, err := readPos(q.db, readApprovals)
		if err != nil {
			return err
		}
		evs, err := rec.Approvals(pos, recordPage)
		if err != nil {
			return fmt.Errorf("queue: read approvals: %w", err)
		}
		if len(evs) == 0 {
			return nil
		}
		if err := q.tx(func(tx *sql.Tx) error {
			for _, e := range evs {
				if err := q.approval(tx, DefaultTeam, e.Turn, e.Approval, e.Decided); err != nil {
					return err
				}
			}
			return savePos(tx, readApprovals, evs[len(evs)-1].Seq)
		}); err != nil {
			return err
		}
		if len(evs) < recordPage {
			return nil
		}
	}
}

// approval applies, in tx, that a call of turn waits for a person (decided
// false) or was answered (decided true). An answer read before its request
// leaves no wait. It settles the turn's session. A turn the queue has no job
// of is not its to settle.
func (q *Queue) approval(tx *sql.Tx, team, turn, approval string, decided bool) error {
	if turn == "" || approval == "" {
		return nil
	}
	var session string
	switch err := tx.QueryRow(`SELECT COALESCE(session, '') FROM jobs WHERE team = ? AND turn = ? AND kind = ?`, team, turn, KindTurn).Scan(&session); {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return fmt.Errorf("queue: read job: %w", err)
	}
	if _, err := tx.Exec(`INSERT INTO approval_waits(team, approval, turn, decided) VALUES(?,?,?,?)
		ON CONFLICT(team, approval) DO UPDATE SET decided = MAX(decided, excluded.decided)`, team, approval, turn, decided); err != nil {
		return fmt.Errorf("queue: write approval: %w", err)
	}
	if session == "" {
		return nil
	}
	return q.settle(tx, team, session)
}

// wakes says an on of report is told of status (deliverStatuses).
func wakes(report, status string) bool {
	switch report {
	case OnReportDone:
		return finalStatus(status)
	case OnReportEvery:
		return status != ""
	}
	return false
}

// routed says an on of report is told of statuses. An on from before 0.6.11
// (no report) keeps the turn ends it was made with.
func routed(report string) bool { return report == OnReportDone || report == OnReportEvery }

// statusEntry is one status change an on is yet to read.
type statusEntry struct {
	on         string
	n          int64
	turn       string
	status     string
	unanswered bool
}

// deliverStatuses gives every asker with unread changes a page of its own,
// read from the queue's change log in change order across all its ons. A
// head not yet due pauses only that asker; entries are never skipped to send
// a later one.
//
// Which statuses wake an asker is its on's report (wakes): done, only a final
// one (answered, input-required, failed, rejected, stopped), once its own
// turn has ended, so it carries the reply; every, each change, at once. An
// entry its report does not wake on is passed, as is one whose turn has no
// job in this queue: it has nothing to deliver, and it must not stop the
// asker's later entries or any other asker's.
func (q *Queue) deliverStatuses(team string, to func(string) (DeliverTo, bool, error), name func(string) string, agent AgentOf) (n int, err error) {
	rows, err := q.db.Query(`SELECT DISTINCT o.session FROM ons o WHERE o.team = ? AND o.off IS NULL AND o.subject = '' AND o.filter IS NOT NULL
		AND o.report IN ('done', 'every') AND EXISTS (SELECT 1 FROM status_changes c WHERE c.team = o.team
			AND c.session = json_extract(o.filter, '$.session') AND c.n > COALESCE(o.status_cursor, 0))
		ORDER BY o.session`, team)
	if err != nil {
		return 0, fmt.Errorf("queue: read askers: %w", err)
	}
	var askers []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			rows.Close()
			return 0, fmt.Errorf("queue: read askers: %w", err)
		}
		askers = append(askers, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("queue: read askers: %w", err)
	}
	for _, asker := range askers {
		m, err := q.deliverTo(team, asker, to, name, agent)
		n += m
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

// deliverTo delivers one page of asker's unread status changes, in order,
// and stops at the first not yet due.
func (q *Queue) deliverTo(team, asker string, to func(string) (DeliverTo, bool, error), name func(string) string, agent AgentOf) (n int, err error) {
	rows, err := q.db.Query(`SELECT o.id, c.n, c.turn, c.status, c.unanswered FROM ons o
		JOIN status_changes c ON c.team = o.team AND c.session = json_extract(o.filter, '$.session') AND c.n > COALESCE(o.status_cursor, 0)
		WHERE o.team = ? AND o.session = ? AND o.off IS NULL AND o.subject = '' AND o.filter IS NOT NULL AND o.report IN ('done', 'every')
		ORDER BY c.n, o.id LIMIT ?`, team, asker, recordPage)
	if err != nil {
		return 0, fmt.Errorf("queue: read status changes: %w", err)
	}
	var list []statusEntry
	for rows.Next() {
		var e statusEntry
		if err := rows.Scan(&e.on, &e.n, &e.turn, &e.status, &e.unanswered); err != nil {
			rows.Close()
			return 0, fmt.Errorf("queue: read status changes: %w", err)
		}
		list = append(list, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("queue: read status changes: %w", err)
	}
	pass := func(e statusEntry) error {
		_, err := q.db.Exec(`UPDATE ons SET status_cursor = ? WHERE id = ? AND COALESCE(status_cursor, 0) < ?`, e.n, e.on, e.n)
		return err
	}
	for _, e := range list {
		ons, err := q.watchOns(`off IS NULL`, `team = ? AND id = ?`, team, e.on)
		if err != nil {
			return n, err
		}
		if len(ons) == 0 || e.turn == "" || !wakes(ons[0].report, e.status) {
			if err := pass(e); err != nil {
				return n, err
			}
			continue
		}
		o := ons[0]
		final := finalStatus(e.status)
		key := "status/" + strconv.FormatInt(e.n, 10)
		if read, err := q.onRead(o.id, key); err != nil {
			return n, err
		} else if read {
			if err := pass(e); err != nil {
				return n, err
			}
			continue
		}
		// A turn that had ended when the on was made is not the on's
		// (markBefore) (Codex review t_924bacbfe6696a82, P2).
		var before int
		switch err := q.db.QueryRow(`SELECT 1 FROM on_fires WHERE on_id = ? AND key = ? AND error = ?`, o.id, e.turn, beforeOn).Scan(&before); {
		case err == nil:
			if err := pass(e); err != nil {
				return n, err
			}
			continue
		case !errors.Is(err, sql.ErrNoRows):
			return n, err
		}
		q.seen(o.id)
		j, err := q.JobByTurn(team, e.turn)
		if errors.Is(err, ErrNotFound) {
			if err := pass(e); err != nil {
				return n, err
			}
			continue
		}
		if err != nil {
			return n, err
		}
		// Done tells a final status with its turn's reply, so it waits for
		// the turn to end. Every tells each change at once.
		done := o.report == OnReportDone
		if done && final && j.Ended == nil {
			return n, nil
		}
		budget, err := limitsOf(o.limits)
		if err != nil {
			return n, err
		}
		guard := func(tx *sql.Tx) error {
			var off sql.NullInt64
			if err := tx.QueryRow(`SELECT off FROM ons WHERE id = ?`, o.id).Scan(&off); err != nil {
				return err
			}
			if off.Valid {
				return errNotDue
			}
			return nil
		}
		id, why, err := q.deliverNotice(team, o.id, asker, o.maker.Turn, j, to, name, agent, budget, guard,
			resultNotice{key: key, status: e.status, quiet: e.unanswered})
		if errors.Is(err, ErrFull) {
			return n, nil
		}
		if err != nil && !errors.Is(err, errNotDue) {
			return n, err
		}
		if err == nil {
			if err := q.tx(func(tx *sql.Tx) error {
				if _, err := tx.Exec(`INSERT INTO on_fires(on_id, key, job, error, created) VALUES(?,?,?,?,?) ON CONFLICT DO NOTHING`, o.id, key, id, why, nanos(q.now())); err != nil {
					return err
				}
				if _, err := tx.Exec(`UPDATE ons SET status_cursor = ? WHERE id = ? AND COALESCE(status_cursor, 0) < ?`, e.n, o.id, e.n); err != nil {
					return err
				}
				// A notice of a status that is not final does not consume
				// turn-end readiness.
				if done && j.Ended != nil && final {
					if _, err := tx.Exec(`INSERT INTO on_fires(on_id, key, job, error, created) VALUES(?,?,?,?,?)
						ON CONFLICT(on_id, key) DO UPDATE SET job = excluded.job, error = excluded.error`, o.id, e.turn, id, why, nanos(q.now())); err != nil {
						return err
					}
					// A later change of this turn still owed keeps the
					// hold: releaseHeld ends it once that one is told
					// (CodeRabbit on 0.6.14 part B). A later turn's hold
					// stays intact.
					if pending, err := statusPending(tx, o.id, e.turn); err != nil || pending {
						return err
					}
					return clearHold(tx, o.id, e.turn)
				}
				return nil
			}); err != nil {
				return n, err
			}
			q.reportRefused(o.id, asker, j, why)
			if why == "" {
				n++
			}
			continue
		}
		if err := pass(e); err != nil {
			return n, err
		}
	}
	return n, nil
}

// statusPending says whether on onID still has a change of turn of its
// watched session to read.
func statusPending(db reader, onID, turn string) (bool, error) {
	var pending bool
	err := db.QueryRow(`SELECT EXISTS(SELECT 1 FROM ons o JOIN status_changes c ON c.team = o.team
		AND c.session = json_extract(o.filter, '$.session') AND c.n > COALESCE(o.status_cursor, 0)
		WHERE o.id = ? AND c.turn = ?)`, onID, turn).Scan(&pending)
	if err != nil {
		return false, fmt.Errorf("queue: read status changes: %w", err)
	}
	return pending, nil
}
