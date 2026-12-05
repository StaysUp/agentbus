package queue

// An on over a session: "when a turn of session S completes, deliver its reply
// to session T". It is the public on (POST /api/v0/ons, 0.6.8): an event kind
// on the record and a filter, never one turn. Opening a session with a turn's
// token registers one for the opener (api/on.go, reportToOpener), which is how
// ask_agent, review_turn and run_command hear back.
//
// When it delivers is its report (his call, 0.6.11: asked work reports back
// once, when done). OnReportDone, the default: a turn of S that ends is held, not
// delivered, while S still has work of its own in flight (waits); the held
// turn, always S's latest, is delivered once nothing is. So a builder that asks
// a review, reads it, runs a command, reads that, and finishes wakes its asker
// once, with its last turn's result, and a turn that fails or is stopped with
// nothing in flight still reports. OnReportEvery delivers each turn as it ends,
// as every on did before 0.6.11. An asker that wants neither opens the session
// with report none (no on) and reads the record, or registers its own.
//
// The check is level-triggered: each tick re-reads, for every done on holding
// a turn, whether its session waits on anything, from control's tables only.
// Whatever ends that work (a result delivered and read, a delivery refused, a
// command lost), the next tick sees nothing in flight and delivers, so no
// edge can be missed. In flight for a session S is:
//
//   - a turn of S that has not ended, or has ended and an on over S has not
//     read it yet (a delivered result not yet handled is one such turn);
//   - an on over one turn or command that delivers into S and has not fired;
//   - an on over another session X that delivers into S (S's ask, review or
//     command) and holds a result, has not read a turn of X, or whose X is
//     itself in flight, recursively.
//
// A turn is read when the on has an on_fires row for it: delivered, refused
// or held. The turns that had ended when the on was made get a row marked
// beforeOn as it is made (RegisterWatchOn, markBefore), in the same write, so
// no time comparison decides which turns are the on's. Their turn.ended may
// sit before the on's cursor or after it (control writes turn.ended after the
// job ends, jobs/ended.go); either way the on never sends them. A turn that
// ends later has its turn.ended after the cursor, so the on will read it.
//
// An on made before 0.6.11 has no report (NULL; this build always writes one)
// and none of those marks. It keeps the behaviour it was made with: it
// reports every turn (storedReport). Such ons are the open asks of sessions
// that ran across the upgrade, so the cost is a few extra wake-ups, once, and
// no wake-up can be lost. (A migration that marked them was tried and, in two
// review rounds, could not tell their turns apart without times.)
//
// What a done on sends is the session's turn that ended last among those it
// read itself (lastRead), and it sends it only from the write that makes the
// delivery, which re-checks the whole condition above (releaseHeld).
//
// Prior art (_references/). Temporal's child workflow reports to its parent
// once, when it closes (RecordChildExecutionCompleted); its activities, timers
// and signals in between never wake the parent. Kubernetes' Job controller is
// level-based: each sync recounts the Job's pods from the current state and
// sets Complete once none is active (pkg/controller/job, syncJob), so a missed
// pod event delays the condition rather than losing it. This takes Temporal's
// once-on-close and Kubernetes' recount-each-sync.
//
// It reads the record as the put-away's on does (recordon.go): a cursor, the
// record seq it has read to, moved past each turn.ended it reads. A fire is
// kept in on_fires keyed by the turn, and the delivered turn's key is the on
// and the turn (ResultKey), so a second tick or a restart delivers nothing
// twice. It starts reading at the record's end when it is made, so it fires
// only on turns that end after it: an on never starts work by itself.
//
// It repeats, so it must not deliver in a circle: an on whose delivery would
// reach its own watched session again through live ons over sessions is
// refused (ErrCycle). Registering an on costs nothing; each turn it delivers
// is a turn its maker asked for, at the maker's depth, under the same turn
// caps as an ask (deliverResult), so a chain of ons stops where a chain of asks
// does.
//
// Prior art (_references/). Temporal pushes: a signal names the workflow it
// goes to, and a caller hears a run end through completion callbacks set when
// the run starts (frontend/workflow_handler.go, CompletionCallbacks), a
// per-run shape that the "no shortcuts" rule leaves to apps here. Buildkite's
// agent hooks (pre-command, post-command, pre-exit; internal/job/executor.go)
// are standing scripts per phase of every job, configured once, never per job.
// NATS JetStream's consumer is this on's shape: filter subjects plus a durable
// position in the stream (server/consumer.go, FilterSubjects).

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// When an on over a session delivers (On.Report).
const (
	// OnReportDone delivers the session's latest ended turn once the session
	// has nothing in flight: one result per piece of asked work. The default.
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
		if _, err := tx.Exec(`INSERT INTO ons(id, team, event, subject, session, maker, idem_key, created, limits, cursor, filter, report) VALUES(?,?,?,'',?,?,?,?,?,?,?,?)`,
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
		return nil
	})
	if errors.Is(err, errFound) {
		return q.GetOn(team, o.ID)
	}
	if err != nil {
		return On{}, err
	}
	return o, nil
}

// RefusedReporter records that on did not deliver work's result to session,
// and why. Control writes it to the record (delivery.refused). An error
// leaves the result pending for another check.
type RefusedReporter func(on, session string, work Job, why string) error

// ReportRefusedWith sets how the queue records a delivery it refused. Set it
// before the queue is used; without it a refusal is kept in on_fires only.
func (q *Queue) ReportRefusedWith(r RefusedReporter) { q.refused = r }

// reportRefused records why on did not deliver work's result, when set.
func (q *Queue) reportRefused(on, session string, work Job, why string) error {
	if why != "" && q.refused != nil {
		return q.refused(on, session, work, why)
	}
	return nil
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
		rows, err := tx.Query(`SELECT session FROM ons WHERE team = ? AND subject = '' AND off IS NULL AND json_extract(filter, '$.session') = ?`, team, s)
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

// FireWatchOns is the control loop's check for ons over a session: for each
// live one, it reads the record's turn.ended events past its cursor and moves
// the cursor. An every on delivers each turn of its watched session it reads,
// as FireOns does for an on over one turn. A done on holds the turn instead,
// and then, read or not this tick, delivers the turn it holds once its session
// has nothing in flight (waits). It says how many turns it queued. to, name and
// agent are FireOns'. A full queue stops the check with no error and leaves the
// cursor and the held turn, to try again later.
func (q *Queue) FireWatchOns(team string, read RecordReader, to func(session string) (DeliverTo, bool, error), name func(id string) string, agent AgentOf) (int, error) {
	if read == nil {
		return 0, nil
	}
	rows, err := q.db.Query(`SELECT id, event, session, maker, filter, limits, COALESCE(cursor, 0), COALESCE(report, '') FROM ons
		WHERE team = ? AND subject = '' AND filter IS NOT NULL AND off IS NULL ORDER BY created, id`, team)
	if err != nil {
		return 0, fmt.Errorf("queue: list ons: %w", err)
	}
	var ons []watchOn
	for rows.Next() {
		var l watchOn
		var mk, fl string
		if err := rows.Scan(&l.id, &l.event, &l.session, &mk, &fl, &l.limits, &l.cursor, &l.report); err == nil {
			l.report = storedReport(l.report)
			err = json.Unmarshal([]byte(mk), &l.maker)
			if err == nil {
				err = json.Unmarshal([]byte(fl), &l.filter)
			}
			if err != nil {
				rows.Close()
				return 0, fmt.Errorf("queue: read on: %w", err)
			}
		} else {
			rows.Close()
			return 0, fmt.Errorf("queue: list ons: %w", err)
		}
		ons = append(ons, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	for _, o := range ons {
		budget, err := limitsOf(o.limits)
		if err != nil {
			return n, err
		}
		evs, err := read(recordKindOf(o.event), o.cursor, recordPage)
		if err != nil {
			return n, err
		}
		for _, e := range evs {
			// A removal since the list was read wins, as in FireOns.
			if off, err := q.onOff(o.id); err != nil {
				return n, err
			} else if off {
				break
			}
			// A turn job of the watched session: deliver its reply, or hold it.
			// Any other event (another session's turn, a turn this queue never
			// ran) only moves the cursor.
			did, why, fired, held := "", "", false, ""
			j, err := q.JobByTurn(team, e.Turn)
			if err == nil {
				// A turn this on has read already, such as one that had ended
				// when the on was made (its row is written then), only moves the
				// cursor, even when its turn.ended is written after that.
				if read, rerr := q.onRead(o.id, e.Turn); rerr != nil {
					return n, rerr
				} else if read {
					j = Job{}
				}
			}
			switch {
			case errors.Is(err, ErrNotFound):
			case err != nil:
				return n, err
			case j.Kind == KindTurn && string(j.Session) == o.filter.Session && o.report == OnReportDone:
				fired, held = true, j.Turn
			case j.Kind == KindTurn && string(j.Session) == o.filter.Session:
				fired = true
				did, why, err = q.deliverResult(team, o.id, o.session, o.maker.Turn, j, to, name, agent, budget, nil)
				if errors.Is(err, ErrFull) {
					return n, nil // the queue is full: the cursor stays, try again later
				}
				if err != nil {
					return n, err
				}
				if why == "" {
					n++
				}
				if err := q.reportRefused(o.id, o.session, j, why); err != nil {
					return n, err // the cursor stays: the next check reports it again
				}
			}
			if err := q.tx(func(tx *sql.Tx) error {
				if fired {
					// A held turn is read too: its row says so, with no job yet.
					if _, err := tx.Exec(`INSERT INTO on_fires(on_id, key, job, error, created) VALUES(?,?,?,?,?) ON CONFLICT DO NOTHING`,
						o.id, e.Turn, did, why, nanos(q.now())); err != nil {
						return fmt.Errorf("queue: write on fire: %w", err)
					}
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
				return n, err
			}
		}
		if o.report != OnReportDone {
			continue
		}
		did, full, err := q.releaseHeld(team, o, to, name, agent, budget)
		if err != nil {
			return n, err
		}
		if full {
			return n, nil // the queue is full: the turn stays held, try again later
		}
		if did {
			n++
		}
	}
	return n, nil
}

// watchOn is a live on over a session, as FireWatchOns reads it.
type watchOn struct {
	id, event, session, report string
	maker                      Maker
	filter                     OnFilter
	limits                     sql.NullString
	cursor                     int64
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

// releaseHeld delivers the result a done on o holds once its watched session
// has nothing in flight. The result is the session's turn that ended last, by
// the jobs table's end time: not the turn whose turn.ended the on read last,
// which the reconciler may write out of order. did says a turn was queued;
// full says the queue is full and the result stays held.
//
// The rule (Codex reviews t_924bacbfe6696a82 and t_55ddc97f98739a77, three
// races in two rounds): the delivery's own write decides. The checks below
// are a cheap first look; the guard then re-reads, in the transaction that
// would insert the delivery, that no turn of the session is unended and that
// the chosen turn is still the one that ended last. The queue's one
// connection makes that transaction exclusive, so no turn can be queued or
// end between the guard and the insert. A guard that fails makes nothing and
// leaves the result held for a later tick. Temporal records a child's
// completion the same way, as a write conditional on the state it read
// (common/persistence, ConditionFailedError).
//
// The delivery's key (ResultKey) is checked before the guard, so a restart
// between the delivery and the release below finds the delivery made and
// releases it: the asker hears once.
func (q *Queue) releaseHeld(team string, o watchOn, to func(session string) (DeliverTo, bool, error), name func(id string) string, agent AgentOf, budget *Limits) (did, full bool, err error) {
	var held sql.NullString
	var off sql.NullInt64
	if err := q.db.QueryRow(`SELECT held, off FROM ons WHERE id = ?`, o.id).Scan(&held, &off); err != nil {
		return false, false, fmt.Errorf("queue: read on: %w", err)
	}
	if off.Valid || held.String == "" {
		return false, false, nil
	}
	// A first look outside the write; the guard below decides.
	if busy, err := done(q.db, team, o.id, o.filter.Session); err != nil || busy {
		return false, false, err
	}
	latest, err := lastRead(q.db, team, o.id, o.filter.Session)
	if err != nil {
		return false, false, err
	}
	if latest == "" {
		latest = held.String
	}
	j, err := q.JobByTurn(team, latest)
	switch {
	case errors.Is(err, ErrNotFound):
		// Nothing to deliver: let it go, so the on holds nothing it cannot send.
		_, err := q.db.Exec(`UPDATE ons SET held = NULL WHERE id = ? AND held = ?`, o.id, held.String)
		return false, false, err
	case err != nil:
		return false, false, err
	}
	if q.idleSeen != nil {
		q.idleSeen()
	}
	guard := func(tx *sql.Tx) error {
		if busy, err := done(tx, team, o.id, o.filter.Session); err != nil {
			return err
		} else if busy {
			return errNotDue
		}
		if now, err := lastRead(tx, team, o.id, o.filter.Session); err != nil {
			return err
		} else if now != latest {
			return errNotDue
		}
		return nil
	}
	id, why, err := q.deliverResult(team, o.id, o.session, o.maker.Turn, j, to, name, agent, budget, guard)
	switch {
	case errors.Is(err, errNotDue):
		return false, false, nil
	case errors.Is(err, ErrFull):
		return false, true, nil
	case err != nil:
		return false, false, err
	}
	if err := q.reportRefused(o.id, o.session, j, why); err != nil {
		return false, false, err
	}
	err = q.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO on_fires(on_id, key, job, error, created) VALUES(?,?,?,?,?)
			ON CONFLICT(on_id, key) DO UPDATE SET job = excluded.job, error = excluded.error`,
			o.id, latest, id, why, nanos(q.now())); err != nil {
			return fmt.Errorf("queue: write on fire: %w", err)
		}
		// Only the hold it read: one a later turn set meanwhile stays.
		if _, err := tx.Exec(`UPDATE ons SET held = NULL WHERE id = ? AND held = ?`, o.id, held.String); err != nil {
			return fmt.Errorf("queue: release a result: %w", err)
		}
		return nil
	})
	return why == "" && err == nil, false, err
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

// lastRead is the result a done on over session sends: of the turns it has
// read itself (never one marked beforeOn), the one that ended last, by the
// jobs table's end time, and at an equal time the one it read last. "" when
// it has read none.
func lastRead(db reader, team, onID, session string) (string, error) {
	var turn string
	switch err := db.QueryRow(`SELECT j.turn FROM jobs j JOIN on_fires f ON f.on_id = ? AND f.key = j.turn
		WHERE j.team = ? AND j.kind = ? AND j.session = ? AND j.ended IS NOT NULL AND f.error != ?
		ORDER BY j.ended DESC, f.rowid DESC LIMIT 1`, onID, team, KindTurn, session, beforeOn).Scan(&turn); {
	case errors.Is(err, sql.ErrNoRows):
		return "", nil
	case err != nil:
		return "", fmt.Errorf("queue: read a session's turns: %w", err)
	}
	return turn, nil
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
