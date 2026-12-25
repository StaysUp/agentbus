package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
)

// Where a session works is a fact of the session (session.folder): its working
// folder, by its reference, and the runner that holds it. The record writes it
// itself, in the write that opens the session, from the workspace the session
// opens in (followersOf), so no caller can open one and leave it out. A
// session in a workspace that is still being made gets it in the write that
// makes the workspace. A session with no working folder has none, and so has
// one in several folders.

// SessionPlace is where a session works.
type SessionPlace struct {
	// FolderRef is its working folder's reference, or "" when it has none.
	FolderRef string
	// Runner is the machine it belongs to, by its id: the one that holds its
	// folder, else the one that ran its first turn, else its asker's, whose
	// scratch it shares. "" until one of them is known.
	Runner string
}

// SessionFolderEventID is the id of a session's session.folder event.
func SessionFolderEventID(session ids.SessionID) string { return "sf_" + string(session) }

const (
	sessionFolderSQL = `SELECT COALESCE(json_extract(data, '$.folder_ref'), ''), COALESCE(json_extract(data, '$.runner'), '') FROM events
		WHERE session = ? AND kind = 'session.folder' ORDER BY seq LIMIT 1`
	// firstTakenSQL is the machine a session's first turn was taken on: one
	// search of events_taken.
	firstTakenSQL = `SELECT COALESCE(json_extract(data, '$.runner'), '') FROM events
		WHERE kind = 'turn.taken' AND json_extract(data, '$.job_session') = ? ORDER BY seq LIMIT 1`
)

// PlaceOf is where session works: the one reader of it.
func (s *Store) PlaceOf(session ids.SessionID) (SessionPlace, error) {
	seen := map[string]bool{}
	for id := string(session); id != "" && !seen[id]; {
		seen[id] = true
		var p SessionPlace
		err := s.r.QueryRow(sessionFolderSQL, id).Scan(&p.FolderRef, &p.Runner)
		if errors.Is(err, sql.ErrNoRows) {
			err = s.r.QueryRow(firstTakenSQL, id).Scan(&p.Runner)
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return SessionPlace{}, fmt.Errorf("store: read where a session works: %w", err)
		}
		if id != string(session) {
			p.FolderRef = "" // the asker's folder is not this session's
		}
		if p.Runner != "" || p.FolderRef != "" {
			return p, nil
		}
		if id, _, err = s.SessionAsker(id); err != nil {
			return SessionPlace{}, err
		}
	}
	return SessionPlace{}, nil
}

// followersOf are the events that are written with e, in its transaction: the
// session.folder of a session as it opens, or, as a workspace is made, of each
// session that opened in it before. An error stores none of them.
func followersOf(x execer, e event.Event) ([]event.Event, error) {
	switch e.Kind {
	case event.SessionCreated:
		// Nothing opens below a session that was removed (RemoveSession).
		if e.Origin != nil && e.Origin.Session != "" {
			if _, gone, err := removedAt(x, e.Origin.Session); err != nil {
				return nil, err
			} else if gone {
				return nil, ErrSessionRemoved
			}
		}
		if e.Workspace == "" {
			return nil, nil
		}
		var data string
		err := x.QueryRow(`SELECT data FROM events WHERE kind = 'workspace.created' AND json_extract(data, '$.workspace') = ? ORDER BY seq LIMIT 1`, e.Workspace).Scan(&data)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil // still being made: its own write tells it
		}
		if err != nil {
			return nil, fmt.Errorf("store: read the session's folder: %w", err)
		}
		var ws event.Event
		if err := json.Unmarshal([]byte(data), &ws); err != nil {
			return nil, fmt.Errorf("store: read the session's folder: %w", err)
		}
		if f, ok := FolderEvent(e, ws); ok {
			return []event.Event{f}, nil
		}
	case event.WorkspaceCreated:
		if _, ok := FolderEvent(event.Event{}, e); !ok || e.Workspace == "" {
			return nil, nil
		}
		var list string
		if err := x.QueryRow(`SELECT COALESCE(json_group_array(session), '[]') FROM events c
			WHERE kind = 'session.created' AND json_extract(data, '$.workspace') = ?
				AND NOT EXISTS (SELECT 1 FROM events f WHERE f.session = c.session AND f.kind = 'session.folder')`, e.Workspace).Scan(&list); err != nil {
			return nil, fmt.Errorf("store: read the workspace's sessions: %w", err)
		}
		var out []event.Event
		for _, session := range decodeList(list) {
			f, _ := FolderEvent(event.Event{Session: session, Time: e.Time}, e)
			out = append(out, f)
		}
		return out, nil
	}
	return nil, nil
}

// FolderEvent is the session.folder of the session created opened, in the
// workspace ws made. ok is false when ws has no folder, or several.
func FolderEvent(created, ws event.Event) (f event.Event, ok bool) {
	ref := ws.FolderRef
	if ref == "" && len(ws.Folders) == 1 {
		ref = ws.Folders[0].FolderRef
	}
	if ref == "" || len(ws.Folders) > 1 {
		return f, false
	}
	return event.Event{ID: SessionFolderEventID(ids.SessionID(created.Session)), Kind: event.SessionFolder, Time: created.Time,
		Session: created.Session, FolderRef: ref, Runner: ws.Machine}, true
}
