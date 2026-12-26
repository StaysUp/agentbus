package queue

// A timer: an on that fires when a time comes (DESIGN_programs.md, section 5).
// It is a row of the ons table, event "timer", with its schedule, the key that
// asks and the saved turn request (timer), and its next due time in UTC (due).
// The control loop that fires the other ons fires the timers that are due
// (FireTimers). Nothing is held in memory, so a restart changes nothing.
//
// One write fires it: the write that makes the turn's job also records the
// firing in on_fires, under the on and the due time, and moves the due time
// (fireTx, called by createAt). So one on and one due time never start two
// turns, and a stop on either side of that write leaves it all or nothing.
//
// A due time is skipped, never made up for:
//
//   - missed: it passed more than timerLate ago, as control was away;
//   - overlap: the turn the timer started before has not ended;
//   - refused: the turn could not be asked for, such as when its agent was
//     removed or the key may not start it.
//
// The timer then goes on from now. The record tells of a skip once
// (on.skipped); overlap and refused for the same cause again, with no turn
// started between, are only counted on the row, so a timer that is refused
// every hour writes one event.
//
// A timer ends when it is removed, or with its key (endTimersTx).

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// OnTimer is a timer's event: its due time came.
const OnTimer = "timer"

// Listed says an on of event is one GET /api/v0/ons lists and a caller may
// remove: one that delivers a result, or a timer. The rest are control's own
// over the record (recordon.go).
func Listed(event string) bool { return Delivers(event) || event == OnTimer }

// Timer is what a timer's row keeps beside the on's: its schedule, who asks and
// what for.
type Timer struct {
	Every    string `json:"every,omitempty"`
	Cron     string `json:"cron,omitempty"`
	Timezone string `json:"timezone,omitempty"`
	// Key is the key that asks for each turn.
	Key string `json:"key"`
	// Turn is the saved turn request, the API's to read.
	Turn json.RawMessage `json:"turn"`
}

func (t Timer) next(from, after time.Time) (time.Time, error) {
	s, err := scheduleOf(t.Every, t.Cron, t.Timezone)
	if err != nil {
		return time.Time{}, err
	}
	next, ok := s.next(from, after)
	if !ok {
		return next, &ScheduleError{errNever}
	}
	return next, nil
}

// FirstDue is when timer o was first due, whatever it has done since; zero for
// any other on.
func (o On) FirstDue() time.Time {
	if o.Timer == nil {
		return time.Time{}
	}
	made := time.Unix(0, o.Created)
	first, err := o.Timer.next(made, made)
	if err != nil {
		return time.Time{}
	}
	return first.UTC()
}

// Why a due time was skipped.
const (
	SkipMissed  = "missed"
	SkipOverlap = "overlap"
	SkipRefused = "refused"
)

// Skip is a timer's latest skipped due time: when it was due, why, and how many
// were skipped for that cause in a row.
type Skip struct {
	Due    time.Time `json:"due"`
	Reason string    `json:"reason"`
	Error  string    `json:"error,omitempty"`
	Times  int       `json:"times"`
	At     time.Time `json:"at"` // when it was skipped
}

// Firing is one due time of a timer, as the write that makes its turn takes it
// (Asked.Fire). next is the due time after it.
type Firing struct {
	On        string
	Due, next time.Time
}

// Fired is Links.Fired: the timer that started a turn, and when it was due.
type Fired struct {
	On  string    `json:"on"`
	Due time.Time `json:"due"`
}

// Key is the idempotency key of the turn f starts. It holds a "/", which no key
// a caller sends may hold.
func (f Firing) Key() string { return "on/" + f.On + "/" + f.Due.UTC().Format(time.RFC3339Nano) }

// timerLate is how late a due time is still kept: past it, it was missed. The
// shortest schedule is a minute, so no due time comes while one is kept.
const timerLate = time.Minute

// RegisterTimer stores a timer that asks for its turn with key t.Key, and into
// session, "" for a new one each time. idem makes it once, as RegisterWatchOn's
// key does. A schedule it cannot keep is a *ScheduleError.
func (q *Queue) RegisterTimer(team string, t Timer, session, idem string, maker Maker) (On, error) {
	now := q.now()
	o := On{ID: NewID("on_"), Team: team, Event: OnTimer, Session: session, Maker: maker, Created: nanos(now), Timer: &t}
	due, err := t.next(time.Unix(0, o.Created), now)
	if err != nil {
		return On{}, err
	}
	o.Due = nanos(due)
	mk, err := json.Marshal(maker)
	if err != nil {
		return On{}, fmt.Errorf("queue: register on: %w", err)
	}
	tm, err := json.Marshal(t)
	if err != nil {
		return On{}, fmt.Errorf("queue: register on: %w", err)
	}
	err = q.tx(func(tx *sql.Tx) error {
		if err := live(tx, team, []string{maker.Key, maker.Turn, t.Key}); err != nil {
			return err
		}
		if idem != "" {
			was, err := onByKey(tx, team, idem)
			switch {
			case err == nil:
				had, err := json.Marshal(was.Timer)
				if err != nil {
					return fmt.Errorf("queue: register on: %w", err)
				}
				if string(had) != string(tm) {
					return ErrKeyConflict
				}
				o = was
				return nil
			case !errors.Is(err, ErrNotFound):
				return err
			}
		}
		if _, err := tx.Exec(`INSERT INTO ons(id, team, event, subject, session, maker, idem_key, created, timer, due) VALUES(?,?,?,'',?,?,?,?,?,?)`,
			o.ID, team, o.Event, session, string(mk), idem, o.Created, string(tm), o.Due); err != nil {
			return fmt.Errorf("queue: register on: %w", err)
		}
		return nil
	})
	if err != nil {
		return On{}, err
	}
	q.tell()
	return o, nil
}

// StartTimer asks for the turn of timer on, due as f says, with f in the job's
// write (Asked.Fire). refused says why it may not be asked for, "" once it was.
// An error is a fault, tried again on the next tick.
type StartTimer func(on On, f Firing) (refused string, err error)

// FireTimers is the control loop's check for timers that are due: each starts
// its turn (start) or is skipped. One write skips a due time: it moves the due
// time and marks the skip due for the record (due.go), so no due time told as
// skipped ever fires. Until the record holds it, the timer waits: its row keeps
// one skip. It says how many turns were started. A fault of one timer holds back
// no other; the first is returned.
func (q *Queue) FireTimers(team string, start StartTimer) (int, error) {
	now := q.now()
	rows, err := q.db.Query(`SELECT `+onCols+` FROM ons WHERE team = ? AND due IS NOT NULL AND off IS NULL AND due <= ? AND COALESCE(skip_due, 0) <= 0 ORDER BY due, id`, team, nanos(now))
	if err != nil {
		return 0, fmt.Errorf("queue: list timers: %w", err)
	}
	var ons []On
	for rows.Next() {
		o, err := scanOn(rows)
		if err != nil {
			rows.Close()
			return 0, fmt.Errorf("queue: list timers: %w", err)
		}
		ons = append(ons, o)
	}
	if err := closeRows(rows); err != nil {
		return 0, fmt.Errorf("queue: list timers: %w", err)
	}
	n := 0
	var fault error
	for _, o := range ons {
		started, err := q.fireTimer(team, o, now, start)
		if started {
			n++
		}
		if err != nil && fault == nil {
			fault = err
		}
	}
	return n, fault
}

func (q *Queue) fireTimer(team string, o On, now time.Time, start StartTimer) (bool, error) {
	due := time.Unix(0, o.Due).UTC()
	next, err := o.Timer.next(time.Unix(0, o.Created), now)
	if err != nil {
		return false, err
	}
	s := Skip{Due: due, Times: 1, At: now}
	if now.Sub(due) >= timerLate {
		s.Reason = SkipMissed
	} else if busy, err := q.timerBusy(team, o.ID); err != nil {
		return false, err
	} else if busy {
		s.Reason = SkipOverlap
	} else {
		if s.Error, err = start(o, Firing{On: o.ID, Due: due, next: next}); err != nil || s.Error == "" {
			return err == nil, err
		}
		s.Reason = SkipRefused
	}
	again := o.Skipped != nil && o.Skipped.Reason == s.Reason && o.Skipped.Error == s.Error
	if again {
		s.Times += o.Skipped.Times
	}
	// Each time control was away is told: that is once a return, not once a
	// due time.
	mark := `skip_due`
	if !again || s.Reason == SkipMissed {
		mark = nextDue
	}
	b, err := json.Marshal(s)
	if err != nil {
		return false, fmt.Errorf("queue: skip a timer: %w", err)
	}
	if _, err := q.db.Exec(`UPDATE ons SET due = ?, skipped = ?, skip_due = `+mark+` WHERE id = ? AND due = ? AND off IS NULL`, nanos(next), string(b), o.ID, o.Due); err != nil {
		return false, fmt.Errorf("queue: skip a timer: %w", err)
	}
	q.tell()
	return false, nil
}

// timerBusy says the turn timer on started last has not ended, or a turn goes on
// with it as its vendor could not be reached (retry.go).
func (q *Queue) timerBusy(team, on string) (bool, error) {
	var id string
	var open bool
	err := q.db.QueryRow(`SELECT j.id, j.ended IS NULL FROM on_fires f JOIN jobs j ON j.id = f.job
		WHERE f.on_id = ? ORDER BY f.created DESC, f.rowid DESC LIMIT 1`, on).Scan(&id, &open)
	if err == nil && !open {
		err = q.db.QueryRow(goesOnSQL, id, team, Failed, ReasonContinued).Scan(&id)
		open = err == nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("queue: read a timer's turn: %w", err)
	}
	return open, nil
}

// errNotFired: the timer was removed, or that due time is over. No turn is made.
var errNotFired = errors.New("queue: the timer is not due")

// fireTx records that f started job, and moves its timer's due time, in the
// write that makes job.
func (q *Queue) fireTx(tx *sql.Tx, f Firing, job string) error {
	res, err := tx.Exec(`UPDATE ons SET due = ?, skipped = NULL WHERE id = ? AND due = ? AND off IS NULL`, nanos(f.next), f.On, nanos(f.Due))
	if err != nil {
		return fmt.Errorf("queue: move a timer: %w", err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errNotFired
	}
	if _, err := tx.Exec(`INSERT INTO on_fires(on_id, key, job, created) VALUES(?,?,?,?)`, f.On, f.Due.UTC().Format(time.RFC3339Nano), job, nanos(q.now())); err != nil {
		return fmt.Errorf("queue: write on fire: %w", err)
	}
	return nil
}

// endTimersTx ends the timers that ask with key, or with a key made below it,
// in the write that revokes key.
func endTimersTx(tx *sql.Tx, team, key string, now time.Time) error {
	if _, err := tx.Exec(`WITH RECURSIVE below(id) AS (
			SELECT ?1 UNION SELECT k.id FROM below b CROSS JOIN api_keys k ON k.team = ?2 AND k.made_by = b.id)
		UPDATE ons SET off = ?3, off_why = ?4 WHERE team = ?2 AND due IS NOT NULL AND off IS NULL
			AND json_extract(timer, '$.key') IN (SELECT id FROM below)`, key, team, nanos(now), OnKeyEnded); err != nil {
		return fmt.Errorf("queue: end a key's timers: %w", err)
	}
	return nil
}
