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

// reportRefusals publishes saved notices, including those of removed ons.
// A failed item is left for the next pass; pagination moves past it so later
// notices are still tried. Scheduling calls this after visiting its ons.
func (q *Queue) reportRefusals(team string) error {
	if q.refused == nil {
		return nil
	}
	const page = 100
	var after int64
	var first error
	for {
		rows, err := q.db.Query(`SELECT f.rowid, f.refusal FROM on_fires f JOIN ons o ON o.id = f.on_id
			WHERE o.team = ? AND f.refusal IS NOT NULL AND f.rowid > ? ORDER BY f.rowid LIMIT ?`, team, after, page)
		if err != nil {
			return errors.Join(first, err)
		}
		type item struct {
			row int64
			raw string
		}
		var pending []item
		for rows.Next() {
			var p item
			if err := rows.Scan(&p.row, &p.raw); err != nil {
				rows.Close()
				return errors.Join(first, err)
			}
			pending = append(pending, p)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return errors.Join(first, err)
		}
		for _, p := range pending {
			after = p.row
			var notice Refusal
			err := json.Unmarshal([]byte(p.raw), &notice)
			if err == nil {
				err = q.refused(notice)
			}
			if err == nil {
				_, err = q.db.Exec(`UPDATE on_fires SET refusal = NULL WHERE rowid = ? AND refusal = ?`, p.row, p.raw)
			}
			if err != nil && first == nil {
				first = fmt.Errorf("queue: report refusal: %w", err)
			}
		}
		if len(pending) < page {
			return first
		}
	}
}
