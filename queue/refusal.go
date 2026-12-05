package queue

// A refusal is a terminal delivery outcome, not work left to deliver. Keep its
// notice on the existing fire before acknowledging the result. Publishing it
// can then fail without changing the decision or holding up other work.
//
// As jobs' finisher and turn-end reconciler do, save the fact first, append it
// with a stable event ID, and acknowledge the append last. A restart between
// those writes replays the saved fact, never the policy that decided it.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Refusal is the notice owed for one refused delivery. All fields, including
// the time and reason, are fixed when the refusal is saved.
type Refusal struct {
	On            string    `json:"on"`
	Session       string    `json:"session"`
	OriginSession string    `json:"origin_session"`
	Turn          string    `json:"turn"`
	Reason        string    `json:"reason"`
	Time          time.Time `json:"time"`
}

// RefusedReporter appends a saved refusal to the record. It must be idempotent
// by (On, Turn): a stop after the append but before its acknowledgement retries
// the same notice. An error leaves the notice pending, not the delivery.
type RefusedReporter func(Refusal) error

// ReportRefusedWith sets the notice publisher before the queue is used.
// Without one, refusals remain saved until a publisher is configured.
func (q *Queue) ReportRefusedWith(r RefusedReporter) { q.refused = r }

// refusedResult reads a terminal refusal, not a held/read or beforeOn marker.
func refusedResult(db reader, on, turn string) (string, error) {
	var why string
	err := db.QueryRow(`SELECT error FROM on_fires WHERE on_id = ? AND key = ? AND error != '' AND error != ?`,
		on, turn, beforeOn).Scan(&why)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return why, err
}

// keepRefusal saves the exact notice and terminal outcome in one write. It
// may replace a held/read marker, never an earlier terminal outcome. A done
// on's guard still decides whether a new outcome is due in this write.
func (q *Queue) keepRefusal(on, session string, work Job, why string, guard func(*sql.Tx) error) (string, error) {
	err := q.tx(func(tx *sql.Tx) error {
		if kept, err := refusedResult(tx, on, work.Turn); err != nil {
			return err
		} else if kept != "" {
			why = kept
			return nil
		}
		if guard != nil {
			if err := guard(tx); err != nil {
				return err
			}
		}
		now := q.now().UTC()
		raw, err := json.Marshal(Refusal{On: on, Session: session, OriginSession: ResultSession(work),
			Turn: work.Turn, Reason: why, Time: now})
		if err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO on_fires(on_id, key, job, error, created, refusal) VALUES(?,?,'',?,?,?)
			ON CONFLICT(on_id, key) DO UPDATE SET error = excluded.error, refusal = excluded.refusal
			WHERE on_fires.job = '' AND on_fires.error = ''`, on, work.Turn, why, nanos(now), string(raw))
		return err
	})
	return why, err
}

// RefusalPublisher publishes saved notices independently of delivery scheduling.
// One worker owns it for a team. Its cursor is only work in progress: restarting
// from zero reads the durable pending payloads, with the same stable event IDs.
type RefusalPublisher struct {
	q              *Queue
	team           string
	after, through int64
}

func NewRefusalPublisher(q *Queue, team string) *RefusalPublisher {
	return &RefusalPublisher{q: q, team: team}
}

const refusalPage = 100

// Publish tries at most one page, including notices of removed ons. A round
// has a fixed upper bound, so continuous arrivals cannot postpone retry of an
// earlier failed item forever. Wrapping starts a later call, never this page.
// It closes the query before calling the reporter. Stop is checked between
// items; an in-flight reporter must return before its result can be acknowledged.
func (p *RefusalPublisher) Publish(stop <-chan struct{}) error {
	select {
	case <-stop:
		return nil
	default:
	}
	if p.q.refused == nil {
		return nil
	}
	if p.through == 0 {
		if err := p.q.db.QueryRow(`SELECT COALESCE(MAX(f.rowid), 0) FROM on_fires f JOIN ons o ON o.id = f.on_id
			WHERE o.team = ? AND f.refusal IS NOT NULL`, p.team).Scan(&p.through); err != nil {
			return err
		}
		if p.through == 0 {
			return nil
		}
	}
	rows, err := p.q.db.Query(`SELECT f.rowid, f.refusal FROM on_fires f JOIN ons o ON o.id = f.on_id
		WHERE o.team = ? AND f.refusal IS NOT NULL AND f.rowid > ? AND f.rowid <= ?
		ORDER BY f.rowid LIMIT ?`, p.team, p.after, p.through, refusalPage)
	if err != nil {
		return err
	}
	type item struct {
		row int64
		raw string
	}
	var pending []item
	for rows.Next() {
		var v item
		if err := rows.Scan(&v.row, &v.raw); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, v)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var first error
	for _, v := range pending {
		select {
		case <-stop:
			return first
		default:
		}
		p.after = v.row
		var notice Refusal
		err := json.Unmarshal([]byte(v.raw), &notice)
		if err == nil {
			err = p.q.refused(notice)
		}
		if err == nil {
			_, err = p.q.db.Exec(`UPDATE on_fires SET refusal = NULL WHERE rowid = ? AND refusal = ?`, v.row, v.raw)
		}
		if err != nil && first == nil {
			first = fmt.Errorf("queue: report refusal: %w", err)
		}
	}
	if len(pending) < refusalPage || p.after == p.through {
		p.after, p.through = 0, 0
	}
	return first
}

// Run publishes one bounded page at startup and once a second until stop.
// Control runs it beside, never inside, its scheduling sweep and joins it
// before closing the queue and record. It cannot interrupt a blocked reporter.
func (p *RefusalPublisher) Run(stop <-chan struct{}, failed func()) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		if err := p.Publish(stop); err != nil && failed != nil {
			failed()
		}
		select {
		case <-stop:
			return
		case <-t.C:
		}
	}
}
