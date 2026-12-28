package store

import (
	"fmt"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
)

// ScratchOf is the session whose scratch folder session works in, for a session
// with no working folder: itself, or the session whose line it was opened in by
// asking. ok is false for a session that works in a workspace, and for one the
// record does not know.
//
// A no-folder session has no workspace. Its session.created names, where another
// names its workspace, the session whose scratch it works in: itself, or the one
// it shares with. So the place WorkspaceOf answers is a session's id, and it is
// scratch when that session was created naming itself, and no workspace.created
// names it (a session from before workspaces is its own workspace).
func (s *Store) ScratchOf(session ids.SessionID) (owner ids.SessionID, ok bool, err error) {
	place, found, err := s.WorkspaceOf(session)
	if err != nil || !found {
		return "", false, err
	}
	return s.ScratchAt(place)
}

// ScratchAt is ScratchOf for a place WorkspaceOf already answered.
func (s *Store) ScratchAt(place ids.WorkspaceID) (owner ids.SessionID, ok bool, err error) {
	at, _, made, err := s.SessionWorkspace(string(place))
	if err != nil || !made || at != string(place) {
		return "", false, err
	}
	var recorded bool
	if err := s.r.QueryRow(`SELECT EXISTS (SELECT 1 FROM events WHERE kind = ? AND json_extract(data, '$.workspace') = ?)`,
		string(event.WorkspaceCreated), string(place)).Scan(&recorded); err != nil {
		return "", false, fmt.Errorf("store: read scratch: %w", err)
	}
	// The one place a scratch's id is read as its session's.
	return ids.SessionID(place), !recorded, nil
}

// UnderCopy says session, or one above it that asked for it, works in a copy. A
// copy's promise is that the person's folder changes only by an apply, so no
// turn below it in scratch runs with no box (queue/box.go), whoever queues it.
func (s *Store) UnderCopy(session string) (bool, error) {
	seen := map[string]bool{}
	for at := session; at != "" && !seen[at]; {
		seen[at] = true
		ws, found, err := s.WorkspaceOf(ids.SessionID(at))
		if err != nil {
			return false, err
		}
		if found {
			if w, ok, err := s.Workspace(ws); err != nil || ok && w.Sandbox {
				return err == nil, err
			}
		}
		if at, _, err = s.SessionAsker(at); err != nil {
			return false, err
		}
	}
	return false, nil
}
