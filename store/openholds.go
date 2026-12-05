package store

import (
	"database/sql"
	"fmt"
	"sort"
	"sync"
)

// The record's open holds, kept as it goes, for control's once-a-second
// sweep (jobs.CloseLost). A hold is open while the record has a run.started
// of its session and hold and no run.ended (OpenHolds), and a hold once ended
// stays ended: events are only ever appended, each with the next seq. So the
// holds open at seq hi are the ones open at some lo ≤ hi, changed only by the
// run events in (lo, hi], and a sweep reads those, not every run ever stored.
// A hold those events start and the view does not have open may have ended
// before lo, so for it the sweep also reads its session's run.ended up to lo:
// a read that grows with that session's history, made once per such hold.
// Like the session list's folds (snapshotfold.go), the view is the store's
// own read of the record, not a second record: it is made again from the
// events after every start.
//
// (2026-11-29: OpenHolds over the whole record, every second, took 426 ms at
// 50,000 turns and 900 ms at 100,000 on a hosted runner.)

// sweepHoldKey is a hold as OpenHolds groups it: by session, and by the hold
// its run events name. One that names none (an older store's) has a NULL
// hold, a group of its own, apart from a stored "hold": "".
type sweepHoldKey struct {
	session string
	hold    sql.NullString
}

// holdOpen is what an open hold's run.started events say: the greatest turn
// they name, and the first one's seq, which orders the list.
type holdOpen struct {
	turn string
	seq  int64
}

// holdView is the holds open as of seq hi. open is nil until the first read.
type holdView struct {
	mu   sync.Mutex
	hi   int64
	open map[sweepHoldKey]holdOpen
}

// holdRunsSQL is each hold's run events with seq in (lo, hi]: the greatest
// turn they name, the first one's seq, and how many are run.ended. It reads
// that range of events_kind, so a read of new events reads only theirs.
const holdRunsSQL = `SELECT session, json_extract(data, '$.hold') AS hold, MAX(turn), MIN(seq), SUM(kind = 'run.ended') FROM events
	WHERE kind IN ('run.started', 'run.ended') AND seq > ? AND seq <= ?
	GROUP BY session, hold`

// holdEndedSQL counts a hold's run.ended up to seq hi, a NULL hold's too: a
// search of events_session_kind, as runEndedOfHoldSQL is. The hold is in each
// event's data, not the index, so it reads every run.ended of the session up
// to hi. (2026-11-30, hosted runner: a new run's two sweeps took 110 ms in a
// session of 50,000 turns, 0.2 ms in one of 10.)
const holdEndedSQL = `SELECT COUNT(*) FROM events WHERE session = ? AND kind = 'run.ended'
	AND json_extract(data, '$.hold') IS ? AND seq <= ?`

// OpenHoldsNow is OpenHolds(s.Last()), read from the store's view of the open
// holds. The first read reads every run event; each one after reads the run
// events stored since the one before, and for a hold they start that the view
// does not have open, its session's earlier run.ended (holdEndedSQL).
func (s *Store) OpenHoldsNow() ([]OpenHold, error) {
	hi := s.Last()
	v := &s.holds
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.open == nil {
		open, err := s.openHoldsTo(hi)
		if err != nil {
			return nil, err
		}
		v.open, v.hi = open, hi
	} else if hi > v.hi {
		if err := s.refreshHolds(v, hi); err != nil {
			return nil, err
		}
	}
	return v.list(), nil
}

// holdRun is one hold's run events in a range.
type holdRun struct {
	key   sweepHoldKey
	open  holdOpen
	ended int
}

// holdRuns reads query, holdRunsSQL or a narrowing of it, over (lo, hi].
func (s *Store) holdRuns(query string, lo, hi int64) ([]holdRun, error) {
	rows, err := s.r.Query(query, lo, hi)
	if err != nil {
		return nil, fmt.Errorf("store: read holds: %w", err)
	}
	defer rows.Close()
	var out []holdRun
	for rows.Next() {
		var r holdRun
		if err := rows.Scan(&r.key.session, &r.key.hold, &r.open.turn, &r.open.seq, &r.ended); err != nil {
			return nil, fmt.Errorf("store: read holds: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// openHoldsTo is the holds open at seq hi, from every run event up to it.
func (s *Store) openHoldsTo(hi int64) (map[sweepHoldKey]holdOpen, error) {
	runs, err := s.holdRuns(holdRunsSQL+` HAVING SUM(kind = 'run.ended') = 0`, 0, hi)
	if err != nil {
		return nil, err
	}
	open := make(map[sweepHoldKey]holdOpen, len(runs))
	for _, r := range runs {
		open[r.key] = r.open
	}
	return open, nil
}

// refreshHolds brings v from v.hi to hi by the run events between. A hold
// they end is closed; one they only start is open, unless the record ended it
// before v.hi; one open stays open, its turn the greatest named. v changes
// only once every read is done, so a read that fails is tried again from the
// same seq at the next call.
func (s *Store) refreshHolds(v *holdView, hi int64) error {
	runs, err := s.holdRuns(holdRunsSQL, v.hi, hi)
	if err != nil {
		return err
	}
	var closed []sweepHoldKey
	opened := map[sweepHoldKey]holdOpen{}
	for _, r := range runs {
		was, open := v.open[r.key]
		switch {
		case r.ended > 0:
			closed = append(closed, r.key)
		case open:
			was.turn = max(was.turn, r.open.turn)
			opened[r.key] = was
		default:
			var n int
			if err := s.r.QueryRow(holdEndedSQL, r.key.session, r.key.hold, v.hi).Scan(&n); err != nil {
				return fmt.Errorf("store: read holds: %w", err)
			}
			if n == 0 {
				opened[r.key] = r.open
			}
		}
	}
	for _, k := range closed {
		delete(v.open, k)
	}
	for k, h := range opened {
		v.open[k] = h
	}
	v.hi = hi
	return nil
}

// list is v's open holds as OpenHolds lists them, by their first seq.
func (v *holdView) list() []OpenHold {
	if len(v.open) == 0 {
		return nil
	}
	type held struct {
		h   OpenHold
		seq int64
	}
	all := make([]held, 0, len(v.open))
	for k, o := range v.open {
		all = append(all, held{OpenHold{Session: k.session, Hold: k.hold.String, Turn: o.turn}, o.seq})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].seq < all[j].seq })
	out := make([]OpenHold, len(all))
	for i, a := range all {
		out[i] = a.h
	}
	return out
}
