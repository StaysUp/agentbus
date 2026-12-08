package queue

// An on over a session: "when a turn of session S completes, tell session
// T". It is the public on (POST /api/v0/ons, 0.6.8); opening a session with a
// turn's token registers one for the opener (api/on.go, reportToOpener), which
// is how ask_agent, review_turn and run_command hear back.
//
// Report every delivers each turn of S as it ends, read from the record's
// turn.ended (FireWatchOns), and is told of each of S's status changes at
// once, through the outbox. Report done (the default) is told of
// S's final statuses only, once per change, through control's ordered status
// outbox (deliverStatuses, watchstatus.go). The queue settles S's status as
// each turn job of it starts and ends, in that transaction (watchstatus.go
// settle): the quiet-unanswered input-required, or failed for a turn that
// failed with no status of its own. That status reaches the asker like any
// other. A done on
// still reads S's turn ends: it holds them until S has nothing in flight
// (waits) and owes no notice (releaseHeld). The held turns are readiness
// work, never notices of their own.
//
// The check is level-triggered, as Kubernetes' Job controller recounts its
// pods each sync (pkg/controller/job, syncJob): each tick re-reads, for every
// done on holding a turn, whether its session waits on anything, so no edge
// can be missed. Temporal's child workflow reports to its parent once, when it
// closes (RecordChildExecutionCompleted); this takes that once per change.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// When an on over a session delivers (On.Report).
const (
	// OnReportDone delivers attention status changes, or one unanswered notice
	// when the session goes quiet without an answer. The default.
	OnReportDone = "done"
	// OnReportEvery delivers each of the session's turns as it ends.
	OnReportEvery = "every"
)

// reportOf is the report a caller sends: OnReportDone unless it is
// OnReportEvery.
func reportOf(r string) string {
	if r == OnReportEvery {
		return OnReportEvery
	}
	return OnReportDone
}

// storedReport is the report of an on as stored: "" for an on made before
// 0.6.11, which reports every turn, as all ons did then.
func storedReport(r string) string {
	if r == "" {
		return OnReportEvery
	}
	return reportOf(r)
}

// ErrOtherReport: a live on over the session to the same target already
// delivers with another report.
var ErrOtherReport = errors.New("queue: a live on over the session reports otherwise")

// OnFilter is what an on over a session matches: the session whose turns it
// watches.
type OnFilter struct {
	Session string `json:"session,omitempty"`
}

// WatchEvents are the events an on over a session may name. turn.completed
// reads the record's turn.ended, which control writes once for every ended
// turn job, however it ended.
var WatchEvents = []string{OnTurnCompleted}

// recordKindOf is the record kind an on's event reads.
func recordKindOf(event string) string {
	if event == OnTurnCompleted {
		return "turn.ended"
	}
	return ""
}

// ErrCycle: an on over a session would deliver in a circle, back into the
// session it watches.
var ErrCycle = errors.New("queue: an on would deliver in a circle")

// RegisterWatchOn stores an on over session filter.Session that delivers the
// replies of its turns that end from now on to session to, as report says
// (OnReportDone or OnReportEvery; "" is OnReportDone), run on maker's agent, the
// delivered turn held to budget (nil for the main token's). from is the record
// seq it starts reading after: the record's end now.
//
// key makes it once, as POST /api/v0/turns: a key already used returns its on
// (removed or not) when the fields match, else ErrKeyConflict. A live on of
// the same event, filter and target is returned rather than a second one, so
// a session's results are delivered once, and a key sent then is bound to it;
// one that reports otherwise is ErrOtherReport. An on whose delivery would come back
// round to the watched session, itself included, is ErrCycle.
func (q *Queue) RegisterWatchOn(team, event string, filter OnFilter, to, report, key string, maker Maker, budget *Limits, from int64) (On, error) {
	q.watchMu.Lock()
	defer q.watchMu.Unlock()

	if recordKindOf(event) == "" {
		return On{}, fmt.Errorf("%w: %q", ErrUnknownEvent, event)
	}
	if filter.Session == "" || to == "" || (report != "" && report != OnReportDone && report != OnReportEvery) {
		return On{}, ErrBadState
	}
	report = reportOf(report)
	mk, err := json.Marshal(maker)
	if err != nil {
		return On{}, fmt.Errorf("queue: register on: %w", err)
	}
	fl, err := json.Marshal(filter)
	if err != nil {
		return On{}, fmt.Errorf("queue: register on: %w", err)
	}
	o := On{ID: NewID("on_"), Team: team, Event: event, Session: to, Maker: maker, Created: nanos(q.now()), Filter: filter, Report: report}
	same := func(e On) bool {
		return e.Event == event && e.Subject == "" && e.Filter == filter && e.Session == to && e.Report == report
	}
	err = q.tx(func(tx *sql.Tx) error {
		if key != "" {
			existing, err := onByKey(tx, team, key)
			switch {
			case err == nil:
				if !same(existing) {
					return ErrKeyConflict
				}
				o = existing
				return nil
			case !errors.Is(err, ErrNotFound):
				return err
			}
		}
		var id, live string
		switch err := tx.QueryRow(`SELECT id, COALESCE(report, '') FROM ons WHERE team = ? AND event = ? AND subject = '' AND session = ? AND filter = ? AND off IS NULL
			ORDER BY created, id LIMIT 1`, team, event, to, string(fl)).Scan(&id, &live); {
		case err == nil && storedReport(live) != report:
			return ErrOtherReport
		case err == nil:
			// One live on per watched session and target: a second would
			// deliver every result twice. A key sent with it is bound to the
			// on it returns (Codex review t_58b5f94f2ace24d3, P2), so a reuse
			// with other fields is a conflict and a retry after a removal
			// returns this on rather than make another.
			if key != "" {
				if _, err := tx.Exec(`INSERT INTO on_keys(team, key, on_id) VALUES(?,?,?)`, team, key, id); err != nil {
					return fmt.Errorf("queue: bind on key: %w", err)
				}
			}
			o.ID = id
			return committed{errFound} // keep the bound key
		case !errors.Is(err, sql.ErrNoRows):
			return fmt.Errorf("queue: register on: %w", err)
		}
		if circle, err := reaches(tx, team, to, filter.Session); err != nil {
			return err
		} else if circle {
			return ErrCycle
		}
		// The on reads the watched session's status changes from now on:
		// its cursor starts at the queue's latest change, in this write.
		if _, err := tx.Exec(`INSERT INTO ons(id, team, event, subject, session, maker, idem_key, created, limits, cursor, filter, report, status_cursor)
			VALUES(?,?,?,'',?,?,?,?,?,?,?,?,(SELECT COALESCE(MAX(n), 0) FROM status_changes))`,
			o.ID, team, event, to, string(mk), key, o.Created, limitsColumn(budget), from, string(fl), report); err != nil {
			return fmt.Errorf("queue: register on: %w", err)
		}
		// The watched session's turns that have already ended are not this
		// on's to read: control writes a turn's turn.ended after its job ends,
		// so each may already sit before from. Marked read now, in the same
		// write, so none can count as unread for ever (unread).
		if err := markBefore(tx, team, o.ID, filter.Session); err != nil {
			return err
		}
		// The first on over a session starts the team's shared position
		// (FireWatchOns) here. A later one finds it set: its events before
		// that position ended before it was made (marked above), and those
		// after from it reads. When this is the only live on of its event,
		// the position moves up to from: the tick read nothing while no on
		// was live (readWatched), and nothing before from is this on's.
		if _, err := tx.Exec(`INSERT INTO watch_cursors(team, kind, seq) VALUES(?1,?2,?3)
			ON CONFLICT(team, kind) DO UPDATE SET seq = excluded.seq
			WHERE watch_cursors.seq < excluded.seq AND NOT EXISTS (SELECT 1 FROM ons WHERE team = ?1 AND event = ?4 AND id != ?5 AND off IS NULL AND subject = '' AND filter IS NOT NULL)`,
			team, recordKindOf(event), from, event, o.ID); err != nil {
			return fmt.Errorf("queue: start the record position: %w", err)
		}

		return nil
	})
	if errors.Is(err, errFound) {
		o, err = q.GetOn(team, o.ID)
	}
	if err != nil {
		return On{}, err
	}
	return o, nil
}

// RefusedReporter records that on did not deliver work's result to session,
// and why. Control writes it to the record (delivery.refused).
type RefusedReporter func(on, session string, work Job, why string)

// ReportRefusedWith sets how the queue records a delivery it refused. Set it
// before the queue is used; without it a refusal is kept in on_fires only.
func (q *Queue) ReportRefusedWith(r RefusedReporter) { q.refused = r }

// reportRefused records why on did not deliver work's result, when set.
func (q *Queue) reportRefused(on, session string, work Job, why string) {
	if why != "" && q.refused != nil {
		q.refused(on, session, work, why)
	}
}

// errFound ends RegisterWatchOn's transaction when a live on already does
// what was asked.
var errFound = errors.New("queue: on found")

// reaches says whether deliveries into session from reach session target
// through live ons over sessions: from itself, or a session an on watching
// from delivers to, and so on.
func reaches(tx *sql.Tx, team, from, target string) (bool, error) {
	seen := map[string]bool{from: true}
	next := []string{from}
	for len(next) > 0 {
		s := next[0]
		next = next[1:]
		if s == target {
			return true, nil
		}
		rows, err := tx.Query(`SELECT session FROM ons WHERE team = ? AND subject = '' AND off IS NULL AND `+watchedSession+` = ?`, team, s)
		if err != nil {
			return false, fmt.Errorf("queue: read ons: %w", err)
		}
		for rows.Next() {
			var to string
			if err := rows.Scan(&to); err != nil {
				rows.Close()
				return false, fmt.Errorf("queue: read ons: %w", err)
			}
			if !seen[to] {
				seen[to] = true
				next = append(next, to)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return false, fmt.Errorf("queue: read ons: %w", err)
		}
	}
	return false, nil
}

// FireWatchOns is the control loop's check for ons over a session. It reads
// the record's turn.ended events once, past the team's shared position
// (watch_cursors), and hands each to the live ons that watch its turn's
// session, found by index (ons_watched). An every on delivers each turn of its
// watched session it reads, as FireOns does for an on over one turn. A done on
// holds the turn instead; each done on that holds a turn (ons_held), and only
// those, ends its hold once the session has nothing in flight and no notice
// is owed (releaseHeld). The queue settled the status in the transaction
// that ended the turn's job; a session whose end awaited work that came back
// with no turn is settled here (settleAwaited). First the status reads the
// record's approvals past its position (ReadApprovals); last the queue's
// ordered status outbox is delivered, independently for each asker
// (deliverStatuses): a done on's notices come only from there. It says how
// many turns it queued. to, name and agent are FireOns'. A full queue stops
// the read of the record with no error and leaves its position, to try again
// later; the check still goes on to the held turns, so a backlog of one on
// never holds back another's release. With no live on, the tick reads no
// turn.ended at all.
//
// So a tick costs two record reads (approvals, turn ends), plus work per
// event read and per on that
// holds a result (#219). This is an informer's shape: one watch of the
// stream, events routed through an index by key (Kubernetes' shared informer
// and its indexers, client-go tools/cache), rather than one list per watcher.
//
// Every write keeps what made a fire once: an on reads a turn once (on_fires),
// and its delivery is keyed (ResultKey). The position moves only past events
// handled, so a restart reads at most a page again and sends nothing twice.
func (q *Queue) FireWatchOns(team string, read RecordReader, to func(session string) (DeliverTo, bool, error), name func(id string) string, agent AgentOf) (int, error) {
	q.watchMu.Lock()
	defer q.watchMu.Unlock()
	if read == nil {
		return 0, nil
	}
	// The status reads the record's approvals it has not read yet, and the
	// record catches up with the queue's status changes, first.
	if err := q.ReadApprovals(); err != nil {
		return 0, err
	}
	if err := q.DrainStatuses(); err != nil {
		return 0, err
	}
	n := 0
	for _, event := range WatchEvents {
		kind := recordKindOf(event)
		// A full queue stops this event's read where it is (its position
		// stays) but not the tick: a done on below may still release its
		// held turn, as a slot can free meanwhile (#219 follow-up, CodeRabbit
		// on df0c86e: one event's backlog held back every release).
		m, _, err := q.readWatched(team, event, kind, read, to, name, agent)
		n += m
		if err != nil {
			return n, err
		}
	}
	held, err := q.watchOns(`held IS NOT NULL AND off IS NULL AND subject = '' AND filter IS NOT NULL`, `team = ?`, team)
	if err != nil {
		return n, err
	}
	for _, o := range held {
		if o.report != OnReportDone {
			continue
		}
		budget, err := limitsOf(o.limits)
		if err != nil {
			return n, err
		}
		q.seen(o.id)
		did, full, err := q.releaseHeld(team, o, to, name, agent, budget)
		if err != nil {
			return n, err
		}
		if full {
			continue // the queue is full: the turn stays held, try again later
		}
		if did {
			n++
		}
	}
	if err := q.settleAwaited(team); err != nil {
		return n, err
	}
	m, err := q.deliverStatuses(team, to, name, agent)
	return n + m, err
}

// readWatched reads one page of the record's events of kind past team's
// shared position and hands each to the live ons of event that watch its
// turn's session. stop says the queue was full: the position stays at the
// last event handled.
func (q *Queue) readWatched(team, event, kind string, read RecordReader, to func(session string) (DeliverTo, bool, error), name func(id string) string, agent AgentOf) (n int, stop bool, err error) {
	var pos int64
	switch err := q.db.QueryRow(`SELECT seq FROM watch_cursors WHERE team = ? AND kind = ?`, team, kind).Scan(&pos); {
	case errors.Is(err, sql.ErrNoRows):
		return 0, false, nil // no on over a session was ever made: nothing to read
	case err != nil:
		return 0, false, fmt.Errorf("queue: read the record position: %w", err)
	}
	// With no live on of event the record is not read: no event in it is
	// any on's to hear (#219 follow-up). The position stays; the next on
	// made moves it up to its own start (RegisterWatchOn), so the events
	// skipped meanwhile are never read.
	var live bool
	if err := q.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM ons WHERE team = ? AND event = ? AND off IS NULL AND subject = '' AND filter IS NOT NULL)`, team, event).Scan(&live); err != nil {
		return 0, false, fmt.Errorf("queue: list ons: %w", err)
	} else if !live {
		return 0, false, nil
	}
	evs, err := read(kind, pos, recordPage)
	if err != nil {
		return 0, false, err
	}

	upto := pos
	defer func() {
		if upto == pos {
			return
		}
		if _, werr := q.db.Exec(`UPDATE watch_cursors SET seq = ? WHERE team = ? AND kind = ? AND seq < ?`, upto, team, kind, upto); werr != nil && err == nil {
			err = fmt.Errorf("queue: move the record position: %w", werr)
		}
	}()
	for _, e := range evs {
		var session, jobKind string
		switch err := q.db.QueryRow(`SELECT session, kind FROM jobs WHERE turn = ? AND team = ? AND kind != ?`, e.Turn, team, KindExec).Scan(&session, &jobKind); {
		case errors.Is(err, sql.ErrNoRows):
			// A turn this queue never ran: no on of it to read.
		case err != nil:
			return n, false, fmt.Errorf("queue: read job: %w", err)
		case jobKind == KindTurn:
			m, full, err := q.handWatched(team, event, session, e, to, name, agent)
			n += m
			if err != nil || full {
				return n, full, err
			}
		}
		upto = e.Seq
	}
	return n, false, nil
}

// handWatched hands record event e, the end of a turn of session, to each
// live on of event over session that has not read it.
func (q *Queue) handWatched(team, event, session string, e RecordEvent, to func(session string) (DeliverTo, bool, error), name func(id string) string, agent AgentOf) (n int, full bool, err error) {
	ons, err := q.watchOns(`subject = '' AND off IS NULL AND filter IS NOT NULL`, `team = ? AND `+watchedSession+` = ? AND event = ?`, team, session, event)
	if err != nil || len(ons) == 0 {
		return 0, false, err
	}
	j, err := q.JobByTurn(team, e.Turn)
	if err != nil {
		return 0, false, err
	}
	for _, o := range ons {
		// An on starts reading after its own cursor: an event at or before it
		// is not its own (made before it, or read before the shared position).
		if e.Seq <= o.cursor {
			continue
		}
		q.seen(o.id)
		// A removal since the ons were read wins, as in FireOns.
		if off, err := q.onOff(o.id); err != nil {
			return n, false, err
		} else if off {
			continue
		}
		// A turn this on has read already, such as one that had ended when
		// the on was made (its row is written then), is not read again, even
		// when its turn.ended is written after that, or read twice across a
		// restart.
		if read, err := q.onRead(o.id, e.Turn); err != nil {
			return n, false, err
		} else if read {
			continue
		}
		did, why, held := "", "", ""
		if o.report == OnReportDone {
			held = j.Turn
		} else {
			budget, err := limitsOf(o.limits)
			if err != nil {
				return n, false, err
			}
			did, why, err = q.deliverResult(team, o.id, o.session, o.maker.Turn, j, to, name, agent, budget, nil)
			if errors.Is(err, ErrFull) {
				return n, true, nil // the queue is full: the position stays, try again later
			}
			if err != nil {
				return n, false, err
			}
			if why == "" {
				n++
			}
			q.reportRefused(o.id, o.session, j, why)
		}
		if err := q.tx(func(tx *sql.Tx) error {
			// A held turn is read too: its row says so, with no job yet.
			if _, err := tx.Exec(`INSERT INTO on_fires(on_id, key, job, error, created) VALUES(?,?,?,?,?) ON CONFLICT DO NOTHING`,
				o.id, e.Turn, did, why, nanos(q.now())); err != nil {
				return fmt.Errorf("queue: write on fire: %w", err)
			}
			if held != "" {
				if _, err := tx.Exec(`UPDATE ons SET held = ? WHERE id = ?`, held, o.id); err != nil {
					return fmt.Errorf("queue: hold a result: %w", err)
				}
			}
			if _, err := tx.Exec(`UPDATE ons SET cursor = ? WHERE id = ? AND COALESCE(cursor, 0) < ?`, e.Seq, o.id, e.Seq); err != nil {
				return fmt.Errorf("queue: move on cursor: %w", err)
			}
			return nil
		}); err != nil {
			return n, false, err
		}
	}
	return n, false, nil
}

// watchedSession is the session an on over a session watches, as SQL. The
// queries that find ons by it name it exactly so, so SQLite matches them to
// the ons_watched index.
const watchedSession = `json_extract(filter, '$.session')`

// watchOns reads the ons over a session that pass live (which names the
// conditions of the index it should use) and where, oldest first.
func (q *Queue) watchOns(live, where string, args ...any) ([]watchOn, error) {
	rows, err := q.db.Query(`SELECT id, event, session, maker, filter, limits, COALESCE(cursor, 0), COALESCE(report, '') FROM ons
		WHERE `+where+` AND `+live+` ORDER BY created, id`, args...)
	if err != nil {
		return nil, fmt.Errorf("queue: list ons: %w", err)
	}
	defer rows.Close()
	var ons []watchOn
	for rows.Next() {
		var l watchOn
		var mk, fl string
		if err := rows.Scan(&l.id, &l.event, &l.session, &mk, &fl, &l.limits, &l.cursor, &l.report); err != nil {
			return nil, fmt.Errorf("queue: list ons: %w", err)
		}
		l.old, l.report = l.report == "", storedReport(l.report)
		if err := json.Unmarshal([]byte(mk), &l.maker); err != nil {
			return nil, fmt.Errorf("queue: read on: %w", err)
		}
		if err := json.Unmarshal([]byte(fl), &l.filter); err != nil {
			return nil, fmt.Errorf("queue: read on: %w", err)
		}
		ons = append(ons, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("queue: list ons: %w", err)
	}
	return ons, nil
}

// seen counts, in tests, an on the tick looked at (watchSeen).
func (q *Queue) seen(id string) {
	if q.watchSeen != nil {
		q.watchSeen(id)
	}
}

// watchOn is a live on over a session, as FireWatchOns reads it.
type watchOn struct {
	id, event, session, report string
	// old: an on from before 0.6.11, which stored no report. It reports
	// every turn as it was made to, and no status (routed).
	old    bool
	maker  Maker
	filter OnFilter
	limits sql.NullString
	cursor int64
}

// onOff says whether on id has been removed.
func (q *Queue) onOff(id string) (bool, error) {
	var off sql.NullInt64
	if err := q.db.QueryRow(`SELECT off FROM ons WHERE id = ?`, id).Scan(&off); err != nil {
		return false, fmt.Errorf("queue: read on: %w", err)
	}
	return off.Valid, nil
}

// onRead says whether on onID has an on_fires row for turn: delivered,
// refused, held, or ended when the on was made.
func (q *Queue) onRead(onID, turn string) (bool, error) {
	var one int
	switch err := q.db.QueryRow(`SELECT 1 FROM on_fires WHERE on_id = ? AND key = ?`, onID, turn).Scan(&one); {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("queue: read on fires: %w", err)
	}
	return true, nil
}

// releaseHeld ends a done on's hold once its session has settled and its
// notice, if one is owed, has gone out. It sets no status: the queue settled
// the session's status as each held turn's job ended (watchstatus.go settle),
// in that transaction. The watcher only delivers what is settled
// (deliverStatuses, which ends the hold as it delivers a final status).
//
// A hold stays while the session still has work in flight (done), or while
// the outbox still owes this on a status of one of the turns it read
// (heldWindow). Both are read again in the write transaction.
func (q *Queue) releaseHeld(team string, o watchOn, _ func(string) (DeliverTo, bool, error), _ func(string) string, _ AgentOf, _ *Limits) (bool, bool, error) {
	var held sql.NullString
	var off sql.NullInt64
	if err := q.db.QueryRow(`SELECT held, off FROM ons WHERE id = ?`, o.id).Scan(&held, &off); err != nil {
		return false, false, err
	}
	if off.Valid || held.String == "" {
		return false, false, nil
	}
	window, err := heldWindow(q.db, team, o.id, o.filter.Session)
	if err != nil {
		return false, false, err
	}
	for _, turn := range window {
		if pending, err := statusPending(q.db, o.id, turn); err != nil || pending {
			return false, false, err
		}
	}
	if busy, err := done(q.db, team, o.id, o.filter.Session); err != nil || busy {
		return false, false, err
	}
	if q.idleSeen != nil {
		q.idleSeen()
	}
	err = q.tx(func(tx *sql.Tx) error {
		var current sql.NullString
		var removed sql.NullInt64
		if err := tx.QueryRow(`SELECT held, off FROM ons WHERE id = ?`, o.id).Scan(&current, &removed); err != nil {
			return err
		}
		if removed.Valid || current.String != held.String {
			return nil
		}
		if busy, err := done(tx, team, o.id, o.filter.Session); err != nil || busy {
			return err
		}
		window, err := heldWindow(tx, team, o.id, o.filter.Session)
		if err != nil {
			return err
		}
		for _, turn := range window {
			if pending, err := statusPending(tx, o.id, turn); err != nil || pending {
				return err
			}
		}
		return clearHold(tx, o.id, held.String)
	})
	return false, false, err
}

// clearHold ends on onID's hold on turn held, if it still holds that one, and
// marks every turn the on has read as settled, so the next hold's window
// (heldWindow) starts after them.
func clearHold(tx *sql.Tx, onID, held string) error {
	res, err := tx.Exec(`UPDATE ons SET held = NULL WHERE id = ? AND held = ?`, onID, held)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	_, err = tx.Exec(`UPDATE on_fires SET settled = 1 WHERE on_id = ? AND settled IS NULL`, onID)
	return err
}

// errNotDue: a held result's session was not idle when its delivery was to be
// written (releaseHeld's guard). Nothing was made; the result stays held.
var errNotDue = errors.New("queue: the held result is not due")

// reader is what reads the queue: the database, or a transaction on it.
type reader interface {
	QueryRow(string, ...any) *sql.Row
	Query(string, ...any) (*sql.Rows, error)
}

// beforeOn is the error column of an on_fires row that marks a turn that had
// ended when the on was made: the on never reads it, and never sends it.
const beforeOn = "ended before the on was made"

// markBefore marks every turn of session that has ended, as of tx, as one on
// onID will never read (beforeOn). RegisterWatchOn calls it in the write that
// makes the on.
func markBefore(tx *sql.Tx, team, onID, session string) error {
	if _, err := tx.Exec(`INSERT INTO on_fires(on_id, key, job, error, created)
		SELECT ?, turn, '', ?, 0 FROM jobs WHERE team = ? AND kind = ? AND session = ? AND ended IS NOT NULL AND COALESCE(turn, '') != ''
		ON CONFLICT DO NOTHING`, onID, beforeOn, team, KindTurn, session); err != nil {
		return fmt.Errorf("queue: mark a session's ended turns: %w", err)
	}
	return nil
}

// heldWindow is the turns of session that on onID has read since its hold
// last cleared (clearHold): never one marked beforeOn, and only ended ones.
// Their order is not the queue's to say (releaseHeld). A hold kept from
// before the settled mark began reads every turn the on has read.
func heldWindow(db reader, team, onID, session string) ([]string, error) {
	rows, err := db.Query(`SELECT j.turn FROM jobs j JOIN on_fires f ON f.on_id = ? AND f.key = j.turn
		WHERE j.team = ? AND j.kind = ? AND j.session = ? AND j.ended IS NOT NULL AND f.error != ? AND f.settled IS NULL`,
		onID, team, KindTurn, session, beforeOn)
	if err != nil {
		return nil, fmt.Errorf("queue: read a session's turns: %w", err)
	}
	defer rows.Close()
	var turns []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, fmt.Errorf("queue: read a session's turns: %w", err)
		}
		turns = append(turns, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("queue: read a session's turns: %w", err)
	}
	return turns, nil
}

// done says, as busy, whether session still has work in flight for on onID
// over it: a turn the on has not read (unread), or work of its own that will
// or may deliver into it (waits). It is the whole condition, read the same way
// outside the write and in it.
func done(db reader, team, onID, session string) (busy bool, err error) {
	if busy, err := unread(db, team, onID, session, false); err != nil || busy {
		return busy, err
	}
	return waits(db, team, session, map[string]bool{})
}

// unread says whether on onID has a turn of session left to read: one not
// ended, or one ended that has no on_fires row of the on. Every turn that had
// ended when the on was made has one (markBefore). An on made before 0.6.11
// (old) has no such marks, so for it only a turn not ended counts: a turn it
// has yet to read may then reach the session after the session's result was
// sent, one message more, never one lost. A turn job with no turn id gets no
// turn.ended, so it counts only while it runs.
func unread(db reader, team, onID, session string, old bool) (bool, error) {
	var one int
	err := db.QueryRow(`SELECT 1 FROM jobs j WHERE j.team = ? AND j.kind = ? AND j.session = ?
		AND (j.ended IS NULL OR (? = 0 AND COALESCE(j.turn, '') != ''
			AND NOT EXISTS (SELECT 1 FROM on_fires f WHERE f.on_id = ? AND f.key = j.turn)))
		LIMIT 1`, team, KindTurn, session, old, onID).Scan(&one)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("queue: read a session's turns: %w", err)
	}
	return true, nil
}

// waits says whether session has work of its own in flight that will, or
// may, deliver into it: an on over one turn or command into it that has not
// fired while its subject is known, or a live on over another session into it
// that holds a result, has a turn to read, or whose session waits in turn.
// seen guards the walk; registration already refuses a circle (ErrCycle).
func waits(db reader, team, session string, seen map[string]bool) (bool, error) {
	seen[session] = true
	var one int
	// An on over one turn or command goes off when it fires (FireOns). One
	// whose subject no job runs (an on left from before 0.6.8 over a turn
	// this queue never had) can never fire, so it does not count; nor does
	// one that fired, whose off a stop kept from being written (FireOns
	// writes the fire and the off apart, and skips it once fired: Codex
	// review t_924bacbfe6696a82, P1).
	err := db.QueryRow(`SELECT 1 FROM ons o WHERE o.team = ? AND o.session = ? AND o.subject != '' AND o.off IS NULL
		AND o.event IN (?, ?) AND EXISTS (SELECT 1 FROM jobs j WHERE j.team = o.team AND j.turn = o.subject)
		AND NOT EXISTS (SELECT 1 FROM on_fires f WHERE f.on_id = o.id AND f.key = o.subject)
		LIMIT 1`, team, session, OnTurnCompleted, OnCommandEnded).Scan(&one)
	switch {
	case err == nil:
		return true, nil
	case !errors.Is(err, sql.ErrNoRows):
		return false, fmt.Errorf("queue: read ons: %w", err)
	}
	rows, err := db.Query(`SELECT id, json_extract(filter, '$.session'), COALESCE(held, ''), report IS NULL FROM ons
		WHERE team = ? AND session = ? AND subject = '' AND filter IS NOT NULL AND off IS NULL AND event = ?`, team, session, OnTurnCompleted)
	if err != nil {
		return false, fmt.Errorf("queue: read ons: %w", err)
	}
	type into struct {
		id, from, held string
		old            bool
	}
	var ins []into
	for rows.Next() {
		var i into
		if err := rows.Scan(&i.id, &i.from, &i.held, &i.old); err != nil {
			rows.Close()
			return false, fmt.Errorf("queue: read ons: %w", err)
		}
		ins = append(ins, i)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("queue: read ons: %w", err)
	}
	for _, i := range ins {
		if i.held != "" {
			return true, nil
		}
		if busy, err := unread(db, team, i.id, i.from, i.old); err != nil || busy {
			return busy, err
		}
		if seen[i.from] {
			continue
		}
		if busy, err := waits(db, team, i.from, seen); err != nil || busy {
			return busy, err
		}
	}
	return false, nil
}

// awaits says whether turn job j's session still has work in flight that will
// come back into it: another turn job of the session not ended (a request
// queued behind it, a retry waiting to start), or work of its own that will
// or may deliver into it (waits: asked work, a command). The queue settles
// the session's status at an end only when it awaits nothing (watchstatus.go
// settle); otherwise a later end, or the tick once the work is over
// (settleAwaited), settles it.
func awaits(db reader, team string, j Job) (bool, error) {
	if j.Session == "" {
		return false, nil
	}
	var one int
	err := db.QueryRow(`SELECT 1 FROM jobs WHERE team = ? AND kind = ? AND session = ? AND id != ? AND ended IS NULL LIMIT 1`,
		team, KindTurn, j.Session, j.ID).Scan(&one)
	switch {
	case err == nil:
		return true, nil
	case !errors.Is(err, sql.ErrNoRows):
		return false, fmt.Errorf("queue: read a session's turns: %w", err)
	}
	return waits(db, team, j.Session, map[string]bool{})
}
