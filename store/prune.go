package store

// What a runner's own store removes once control holds it. A runner's store
// is where its turns are recorded first; control's record is the one source
// of truth (AGENTS.md). Since runner protocol 15 a runner reads a session's
// earlier turns from control (runner/history.go), so once control holds every
// event of a finished turn, the runner's copy of it is a second copy no part
// reads, and it goes: the turn's events, its probes' events, and its calls'
// bodies. A piece is shared by every call that carries it, so it goes only
// once no call or reply names it (SweepPieces).
//
// The file keeps the pages a delete frees, and SQLite writes into them next:
// the file stops growing. Making it smaller rewrites the whole file, which is
// the copy-and-swap tool's work in a maintenance window, never a runner's.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// TurnRef is a turn of a session.
type TurnRef struct {
	Session, Turn string
}

// RecordedTurns are the turns the store holds events of, oldest first.
func (s *Store) RecordedTurns() ([]TurnRef, error) {
	rows, err := s.r.Query(`SELECT session, turn FROM events WHERE turn <> '' GROUP BY session, turn ORDER BY MIN(seq)`)
	if err != nil {
		return nil, fmt.Errorf("store: read turns: %w", err)
	}
	defer rows.Close()
	var out []TurnRef
	for rows.Next() {
		var t TurnRef
		if err := rows.Scan(&t.Session, &t.Turn); err != nil {
			return nil, fmt.Errorf("store: read turns: %w", err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read turns: %w", err)
	}
	return out, nil
}

// HeldEvent is one event of a turn, as a check of what control holds needs
// it: its id and kind, and the call it is of.
type HeldEvent struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Exchange string `json:"exchange,omitempty"`
	// Of, on an event of a call, is how many events of its kind and call
	// the runner holds of the whole turn (HoldingOf). Control's check by
	// kind and call needs that many, however the turn's events are split
	// into asks (Lacks).
	Of int `json:"of,omitempty"`
}

// TurnHolding is everything the store holds of a turn: its events (and its
// run's probes', which name it as their run), and the calls whose request or
// reply it keeps.
type TurnHolding struct {
	Events []HeldEvent
	// Calls and Replies are the exchanges whose request, and whose reply,
	// the store keeps.
	Calls, Replies []string
	// NoID counts events with no id, which no check can find on control.
	NoID int
	// Last is the highest seq of the events read: RemoveTurn removes nothing
	// when the turn has a later one.
	Last int64
}

// turnEvents selects the events of (session, turn) and of the session's
// probes that name turn as their run: what a runner forwards of the turn
// (store.Filter Run), and session.status_changed, which it never sends and
// HoldingOf names to no check.
const turnEvents = `(session = ?1 AND turn = ?2) OR (session = ?1 AND turn = '' AND json_extract(data, '$.run') = ?2)`

// HoldingOf reads what the store holds of (session, turn).
func (s *Store) HoldingOf(session, turn string) (TurnHolding, error) {
	var h TurnHolding
	rows, err := s.r.Query(`SELECT seq, COALESCE(json_extract(data, '$.id'), ''), kind, COALESCE(json_extract(data, '$.exchange'), '')
		FROM events WHERE `+turnEvents+` ORDER BY seq`, session, turn)
	if err != nil {
		return h, fmt.Errorf("store: read a turn: %w", err)
	}
	exchanges := map[string]bool{}
	for rows.Next() {
		var e HeldEvent
		var seq int64
		if err := rows.Scan(&seq, &e.ID, &e.Kind, &e.Exchange); err != nil {
			rows.Close()
			return h, fmt.Errorf("store: read a turn: %w", err)
		}
		// Last counts every event RemoveTurn would remove, a
		// session.status_changed too, which the runner never sends and no
		// check needs.
		h.Last = max(h.Last, seq)
		if e.Kind == "session.status_changed" {
			continue
		}
		if e.ID == "" {
			h.NoID++
			continue
		}
		if e.Exchange != "" {
			exchanges[e.Exchange] = true
		}
		h.Events = append(h.Events, e)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return h, fmt.Errorf("store: read a turn: %w", err)
	}
	// The calls the turn claimed, as RemoveTurn finds them, whether or not an
	// event read here names them.
	claimed, err := s.r.Query(`SELECT exchange FROM call_turns WHERE session = ? AND turn = ?`, session, turn)
	if err != nil {
		return h, fmt.Errorf("store: read a turn: %w", err)
	}
	for claimed.Next() {
		var x string
		if err := claimed.Scan(&x); err != nil {
			claimed.Close()
			return h, fmt.Errorf("store: read a turn: %w", err)
		}
		exchanges[x] = true
	}
	err = claimed.Err()
	claimed.Close()
	if err != nil {
		return h, fmt.Errorf("store: read a turn: %w", err)
	}
	// Each event of a call names how many events of its kind and call the
	// turn holds, so control's count by kind and call is checked against the
	// whole turn, not against the part of it one ask carries.
	type kx struct{ kind, exchange string }
	of := map[kx]int{}
	for _, e := range h.Events {
		if e.Exchange != "" {
			of[kx{e.Kind, e.Exchange}]++
		}
	}
	for i, e := range h.Events {
		if e.Exchange != "" {
			h.Events[i].Of = of[kx{e.Kind, e.Exchange}]
		}
	}
	for x := range exchanges {
		var call, reply int
		if err := s.r.QueryRow(`SELECT EXISTS(SELECT 1 FROM calls WHERE exchange = ?1), EXISTS(SELECT 1 FROM replies WHERE exchange = ?1)`, x).
			Scan(&call, &reply); err != nil {
			return h, fmt.Errorf("store: read a turn: %w", err)
		}
		if call == 1 {
			h.Calls = append(h.Calls, x)
		}
		if reply == 1 {
			h.Replies = append(h.Replies, x)
		}
	}
	return h, nil
}

// Lacking is what control does not hold of a turn a runner holds: event ids,
// and the exchanges whose request or reply it lacks.
type Lacking struct {
	Events  []string `json:"events,omitempty"`
	Calls   []string `json:"calls,omitempty"`
	Replies []string `json:"replies,omitempty"`
}

// Empty says nothing is lacking.
func (l Lacking) Empty() bool { return len(l.Events)+len(l.Calls)+len(l.Replies) == 0 }

// Lacks says what of a runner's holding of (session, turn) this store does
// not hold. An event is held by its id, in the turn or as a probe of its run.
// A model call's event a runner's gateway made is held too when the store
// holds an event of the same kind and call in the session: control's relay
// recorded it under ids of its own (jobs/relay.go). A call's request or reply
// is held when the store keeps that exchange's.
func (s *Store) Lacks(session, turn string, h TurnHolding) (Lacking, error) {
	var out Lacking
	// The fallback by kind and call holds only as many events as control has
	// of that kind and call: a call with two events of one kind, one of them
	// never sent, is not read as held whole (Fable t_359b32b5ad4e4b46 P2).
	// The count wanted is the whole turn's, which each event names (Of): a
	// turn's events go to control in asks of at most 2000, and two events of
	// one call can be in two asks (Fable t_878e27be46364e41). The count in
	// this ask stands only for an event that names none.
	type kx struct{ kind, exchange string }
	inAsk, wants := map[kx]int{}, map[kx]int{}
	for _, e := range h.Events {
		if e.Exchange != "" {
			k := kx{e.Kind, e.Exchange}
			inAsk[k]++
			wants[k] = max(wants[k], e.Of)
		}
	}
	for k, n := range inAsk {
		wants[k] = max(wants[k], n)
	}
	for _, e := range h.Events {
		var n int
		err := s.r.QueryRow(`SELECT EXISTS(SELECT 1 FROM events WHERE session = ?1 AND turn = ?2 AND json_extract(data, '$.id') = ?3)
			OR EXISTS(SELECT 1 FROM events WHERE session = ?1 AND turn = '' AND json_extract(data, '$.id') = ?3 AND json_extract(data, '$.run') = ?2)`,
			session, turn, e.ID).Scan(&n)
		if err != nil {
			return out, fmt.Errorf("store: read a turn: %w", err)
		}
		if n == 0 && e.Exchange != "" {
			var have int
			err = s.r.QueryRow(`SELECT COUNT(*) FROM events WHERE session = ?1 AND kind = ?2 AND json_extract(data, '$.exchange') = ?3
				AND (turn = ?4 OR (turn = '' AND json_extract(data, '$.run') = ?4))`, session, e.Kind, e.Exchange, turn).Scan(&have)
			if err != nil {
				return out, fmt.Errorf("store: read a turn: %w", err)
			}
			if have >= wants[kx{e.Kind, e.Exchange}] {
				n = 1
			}
		}
		if n == 0 {
			out.Events = append(out.Events, e.ID)
		}
	}
	for _, x := range h.Calls {
		var n int
		if err := s.r.QueryRow(`SELECT EXISTS(SELECT 1 FROM calls WHERE exchange = ? AND session = ?)`, x, session).Scan(&n); err != nil {
			return out, fmt.Errorf("store: read a turn: %w", err)
		}
		if n == 0 {
			out.Calls = append(out.Calls, x)
		}
	}
	for _, x := range h.Replies {
		var n int
		if err := s.r.QueryRow(`SELECT EXISTS(SELECT 1 FROM replies WHERE exchange = ?)`, x).Scan(&n); err != nil {
			return out, fmt.Errorf("store: read a turn: %w", err)
		}
		if n == 0 {
			out.Replies = append(out.Replies, x)
		}
	}
	return out, nil
}

// Removed counts what a delete removed.
type Removed struct {
	Events, Calls, Replies int64
}

// Add adds o to r.
func (r *Removed) Add(o Removed) {
	r.Events += o.Events
	r.Calls += o.Calls
	r.Replies += o.Replies
}

// ErrTurnGrew is RemoveTurn's answer when the turn holds more than the
// holding it was given: nothing was removed.
var ErrTurnGrew = errors.New("store: the turn holds more than was checked")

// RemoveTurn deletes, in one transaction, the store's events of (session,
// turn), its probes' events, and the bodies of their calls: what HoldingOf
// read as h. The pieces those bodies named stay until SweepPieces finds no
// call naming them. Call it only for a turn control holds whole, by h: when
// the store holds anything of the turn h does not name (an event after
// h.Last, or a call's request or reply kept since), it removes nothing and
// answers ErrTurnGrew.
func (s *Store) RemoveTurn(session, turn string, h TurnHolding) (Removed, error) {
	var out Removed
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return out, ErrClosed
	}
	tx, err := s.w.Begin()
	if err != nil {
		return out, fmt.Errorf("store: remove a turn: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	// The calls are those the turn's events name, its probes' too, and those
	// the turn claimed (call_turns).
	if _, err := tx.Exec(`CREATE TEMP TABLE IF NOT EXISTS removing (exchange TEXT PRIMARY KEY)`); err != nil {
		return out, fmt.Errorf("store: remove a turn: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM removing`); err != nil {
		return out, fmt.Errorf("store: remove a turn: %w", err)
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO removing(exchange)
		SELECT json_extract(data, '$.exchange') FROM events WHERE (`+turnEvents+`) AND COALESCE(json_extract(data, '$.exchange'), '') <> ''
		UNION SELECT exchange FROM call_turns WHERE session = ?1 AND turn = ?2`, session, turn); err != nil {
		return out, fmt.Errorf("store: remove a turn: %w", err)
	}
	var later int
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM events WHERE (`+turnEvents+`) AND seq > ?3)`, session, turn, h.Last).Scan(&later); err != nil {
		return out, fmt.Errorf("store: remove a turn: %w", err)
	}
	if later == 1 {
		return out, ErrTurnGrew
	}
	checked := func(list []string) map[string]bool {
		m := make(map[string]bool, len(list))
		for _, x := range list {
			m[x] = true
		}
		return m
	}
	for _, q := range []struct {
		sql  string
		seen map[string]bool
	}{{`SELECT exchange FROM calls WHERE exchange IN (SELECT exchange FROM removing)`, checked(h.Calls)},
		{`SELECT exchange FROM replies WHERE exchange IN (SELECT exchange FROM removing)`, checked(h.Replies)}} {
		rows, err := tx.Query(q.sql)
		if err != nil {
			return out, fmt.Errorf("store: remove a turn: %w", err)
		}
		grew := false
		for rows.Next() {
			var x string
			if err := rows.Scan(&x); err != nil {
				rows.Close()
				return out, fmt.Errorf("store: remove a turn: %w", err)
			}
			grew = grew || !q.seen[x]
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return out, fmt.Errorf("store: remove a turn: %w", err)
		}
		if grew {
			return out, ErrTurnGrew
		}
	}
	count := func(q string, args ...any) (int64, error) {
		res, err := tx.Exec(q, args...)
		if err != nil {
			return 0, fmt.Errorf("store: remove a turn: %w", err)
		}
		return res.RowsAffected()
	}
	if out.Calls, err = count(`DELETE FROM calls WHERE exchange IN (SELECT exchange FROM removing)`); err != nil {
		return Removed{}, err
	}
	if out.Replies, err = count(`DELETE FROM replies WHERE exchange IN (SELECT exchange FROM removing)`); err != nil {
		return Removed{}, err
	}
	if _, err = count(`DELETE FROM call_turns WHERE exchange IN (SELECT exchange FROM removing)`); err != nil {
		return Removed{}, err
	}
	if out.Events, err = count(`DELETE FROM events WHERE `+turnEvents, session, turn); err != nil {
		return Removed{}, err
	}
	if _, err := tx.Exec(`DELETE FROM removing`); err != nil {
		return Removed{}, fmt.Errorf("store: remove a turn: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return Removed{}, fmt.Errorf("store: remove a turn: %w", err)
	}
	return out, nil
}

// Counts are how many events, kept requests, replies and pieces the store
// holds.
type Counts struct {
	Events, Calls, Replies, Pieces int64
}

// Count reads the store's Counts.
func (s *Store) Count() (Counts, error) {
	var c Counts
	err := s.r.QueryRow(`SELECT (SELECT COUNT(*) FROM events), (SELECT COUNT(*) FROM calls), (SELECT COUNT(*) FROM replies), (SELECT COUNT(*) FROM pieces)`).
		Scan(&c.Events, &c.Calls, &c.Replies, &c.Pieces)
	if err != nil {
		return c, fmt.Errorf("store: count: %w", err)
	}
	return c, nil
}

// sweepPage is how many pieces SweepPieces reads per page, and sweepDelete
// how many it deletes at most under one hold of the write lock. A delete took
// up to 0.25 ms on a Mac (2026-12-14), most of it the piece's own pages, so
// 200 bound a hold to about 50 ms where a page's 690 held it 177 ms.
const (
	sweepPage   = 2000
	sweepDelete = 200
)

// SweepPieces deletes every piece no call or reply names, and says how many
// went. It reads what the calls and replies name once, from a reader, with no
// lock held. While it runs, every write that names a piece (KeepCall,
// KeepReply, KeepPiece) also notes that piece in the sweep's journal, under
// the store's write lock it holds anyway. Each page then takes the write lock
// only to drop from its candidates the pieces the journal names, and to delete
// the rest: so a piece a call kept after the read still names is never
// swept, and no page reads every call under the lock (the earlier sweep did,
// and held a writer for up to 8 s on a store of 45,000 calls, 2026-12-14).
// One sweep runs at a time.
func (s *Store) SweepPieces() (int64, error) {
	s.sweepMu.Lock()
	defer s.sweepMu.Unlock()
	// The journal starts before the read: a write committed before it is in
	// the read, and one after it in the journal.
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0, ErrClosed
	}
	s.sweepSeen = map[string]bool{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.sweepSeen = nil
		s.mu.Unlock()
	}()
	named, err := s.namedPieces()
	if err != nil {
		return 0, err
	}
	if s.sweepRead != nil {
		s.sweepRead()
	}
	var gone int64
	after := ""
	for {
		orphans, last, err := s.orphansAfter(after, named)
		if err != nil || last == "" {
			return gone, err
		}
		after = last
		for len(orphans) > 0 {
			n := min(len(orphans), sweepDelete)
			d, err := s.deleteOrphans(orphans[:n])
			gone += d
			if err != nil {
				return gone, err
			}
			orphans = orphans[n:]
		}
	}
}

// orphansAfter reads, from a reader and with no lock, the page of pieces
// after the hash after, and says which of them named does not hold, and the
// page's last hash ("" at the end).
func (s *Store) orphansAfter(after string, named map[string]bool) (orphans []string, last string, err error) {
	rows, err := s.r.Query(`SELECT hash FROM pieces WHERE hash > ? ORDER BY hash LIMIT ?`, after, sweepPage)
	if err != nil {
		return nil, "", fmt.Errorf("store: sweep pieces: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, "", fmt.Errorf("store: sweep pieces: %w", err)
		}
		last = h
		if !named[h] {
			orphans = append(orphans, h)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, "", fmt.Errorf("store: sweep pieces: %w", err)
	}
	return orphans, last, nil
}

// deleteOrphans deletes, under the write lock, the candidates the sweep's
// journal does not name, and says how many it deleted.
func (s *Store) deleteOrphans(candidates []string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, ErrClosed
	}
	tx, err := s.w.Begin()
	if err != nil {
		return 0, fmt.Errorf("store: sweep pieces: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	del, err := tx.Prepare(`DELETE FROM pieces WHERE hash = ?`)
	if err != nil {
		return 0, fmt.Errorf("store: sweep pieces: %w", err)
	}
	defer del.Close()
	var gone int64
	for _, h := range candidates {
		if s.sweepSeen[h] {
			continue
		}
		res, err := del.Exec(h)
		if err != nil {
			return 0, fmt.Errorf("store: sweep pieces: %w", err)
		}
		n, _ := res.RowsAffected()
		gone += n
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("store: sweep pieces: %w", err)
	}
	return gone, nil
}

// noteNamed notes, while a sweep runs, the pieces a write names, so the sweep
// keeps them (SweepPieces). Called with s.mu held.
func (s *Store) noteNamed(hashes ...string) {
	if s.sweepSeen == nil {
		return
	}
	for _, h := range hashes {
		s.sweepSeen[h] = true
	}
}

// namedPieces are the hashes every kept call and reply names: a call's
// pieces and the large values of its top, a reply's message, and a piece an
// alias keeps. It reads through the readers, with no lock held.
func (s *Store) namedPieces() (map[string]bool, error) {
	named := map[string]bool{}
	rows, err := s.r.Query(`SELECT pieces, top_pieces FROM calls`)
	if err != nil {
		return nil, fmt.Errorf("store: sweep pieces: %w", err)
	}
	for rows.Next() {
		var list string
		var tops []byte
		if err := rows.Scan(&list, &tops); err != nil {
			rows.Close()
			return nil, fmt.Errorf("store: sweep pieces: %w", err)
		}
		var refs []pieceRef
		if err := json.Unmarshal([]byte(list), &refs); err != nil {
			rows.Close()
			// A list that cannot be read could name any piece: none goes.
			return nil, fmt.Errorf("store: sweep pieces: a call's pieces cannot be read")
		}
		for _, p := range refs {
			named[p.Hash] = true
		}
		ts, err := decodeTopPieces(tops)
		if err != nil {
			rows.Close()
			return nil, fmt.Errorf("store: sweep pieces: a call's top cannot be read")
		}
		for _, t := range ts {
			named[t.hash] = true
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, fmt.Errorf("store: sweep pieces: %w", err)
	}
	for _, q := range []string{`SELECT hash FROM replies`, `SELECT kept FROM piece_aliases`} {
		rows, err := s.r.Query(q)
		if err != nil {
			return nil, fmt.Errorf("store: sweep pieces: %w", err)
		}
		for rows.Next() {
			var h string
			if err := rows.Scan(&h); err != nil {
				rows.Close()
				return nil, fmt.Errorf("store: sweep pieces: %w", err)
			}
			named[h] = true
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, fmt.Errorf("store: sweep pieces: %w", err)
		}
	}
	return named, nil
}

// ExchangeSession is the session of a call: the one whose turn claimed it
// (call_turns), or the one its kept request names.
func (s *Store) ExchangeSession(exchange string) (session string, found bool, err error) {
	err = s.r.QueryRow(`SELECT session FROM call_turns WHERE exchange = ?1
		UNION ALL SELECT session FROM calls WHERE exchange = ?1 LIMIT 1`, exchange).Scan(&session)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("store: read a call: %w", err)
	}
	return session, true, nil
}
