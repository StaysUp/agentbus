package store

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
)

// A session is removed once and for good (session.removed), with every session
// below it: those its turns opened, at any depth. The decision is one write.
// The record keeps all of them, and nothing brings one back.

// ErrSessionRemoved: the session was removed, or the one that would open a
// session was.
var ErrSessionRemoved = errors.New("store: the session was removed")

// ErrTreeGrew: a session was opened below the one to remove since the caller
// read what is below it.
var ErrTreeGrew = errors.New("store: another session is below it now")

const (
	removedSQL = `SELECT time FROM events WHERE session = ? AND kind = 'session.removed' ORDER BY seq LIMIT 1`
	// openedSQL is each session and the one that opened it, in the order they
	// opened. A session opens once.
	openedSQL = `SELECT session, COALESCE(json_extract(data, '$.origin.session'), '') FROM events WHERE kind = 'session.created' ORDER BY seq`
)

// RemovedAt is when session was removed; ok is false for one that was not.
func (s *Store) RemovedAt(session string) (at time.Time, ok bool, err error) {
	return removedAt(s.r, session)
}

func removedAt(x interface {
	QueryRow(string, ...any) *sql.Row
}, session string) (time.Time, bool, error) {
	var at int64
	err := x.QueryRow(removedSQL, session).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("store: read session removal: %w", err)
	}
	return time.Unix(0, at).UTC(), true, nil
}

// Tree is session and every session below it that is not removed, parents
// before what they opened: what removing it takes. Empty when it is removed.
func (s *Store) Tree(session string) ([]string, error) {
	if _, gone, err := s.RemovedAt(session); err != nil || gone {
		return nil, err
	}
	rows, err := s.r.Query(openedSQL)
	if err != nil {
		return nil, fmt.Errorf("store: read the sessions below: %w", err)
	}
	defer rows.Close()
	opened := map[string][]string{}
	for rows.Next() {
		var id, by string
		if err := rows.Scan(&id, &by); err != nil {
			return nil, fmt.Errorf("store: read the sessions below: %w", err)
		}
		if by != "" {
			opened[by] = append(opened[by], id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read the sessions below: %w", err)
	}
	rows.Close()
	seen, all := map[string]bool{session: true}, []string{session}
	for i := 0; i < len(all); i++ {
		for _, id := range opened[all[i]] {
			if !seen[id] {
				seen[id], all = true, append(all, id)
			}
		}
	}
	// One removed before is passed over, never what is below it.
	var out []string
	for _, id := range all {
		_, gone, err := s.RemovedAt(id)
		if err != nil {
			return nil, err
		}
		if !gone {
			out = append(out, id)
		}
	}
	return out, nil
}

// RemoveSession removes the sessions of tree, which Tree read of session and
// the caller checked: one session.removed each, in one write. It writes nothing
// and says ErrTreeGrew when what is below session is no longer tree. A session
// opens in a write under the same lock, and one whose opener is removed does
// not (followersOf), so none is left behind.
func (s *Store) RemoveSession(session string, tree []string, by *event.By, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	is, err := s.Tree(session)
	if err != nil {
		return err
	}
	if len(is) == 0 {
		return nil // removed already
	}
	if !slices.Equal(is, tree) {
		return ErrTreeGrew
	}
	tx, err := s.w.Begin()
	if err != nil {
		return fmt.Errorf("store: write session.removed: %w", err)
	}
	last := s.last
	for _, id := range is {
		e := event.Event{ID: "sr_" + id, Kind: event.SessionRemoved, Time: now.UTC(), Session: id, By: by}
		if id != session {
			e.RemovedWith = session
		}
		if _, _, err = s.appendIn(tx, e); err != nil {
			break
		}
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		_ = tx.Rollback()
		s.last = last
		return err
	}
	s.notify()
	return nil
}

// RemovedWith is session and every session its removal took, in their order.
func (s *Store) RemovedWith(session string) ([]string, error) {
	rows, err := s.r.Query(`SELECT session FROM events WHERE kind = 'session.removed'
		AND (session = ?1 OR json_extract(data, '$.removed_with') = ?1) ORDER BY seq`, session)
	if err != nil {
		return nil, fmt.Errorf("store: read session removal: %w", err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: read session removal: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// OpenSessionsIn says whether a session of workspace ws other than except is
// not removed: one that may still use its copy. A session is of the
// workspace its session.created or a turn.started of it names, or of its own
// id, for one from before workspaces.
func (s *Store) OpenSessionsIn(ws ids.WorkspaceID, except string) (bool, error) {
	var open bool
	err := s.r.QueryRow(`SELECT EXISTS (SELECT 1 FROM (
			SELECT session FROM events WHERE kind = 'session.created' AND json_extract(data, '$.workspace') = ?1
			UNION SELECT session FROM events WHERE kind = 'turn.started' AND json_extract(data, '$.workspace') = ?1
			UNION SELECT session FROM events WHERE session = ?1) o
		WHERE o.session <> '' AND o.session <> ?2
			AND NOT EXISTS (SELECT 1 FROM events r WHERE r.session = o.session AND r.kind = 'session.removed'))`, string(ws), except).Scan(&open)
	if err != nil {
		return false, fmt.Errorf("store: read the workspace's sessions: %w", err)
	}
	return open, nil
}
