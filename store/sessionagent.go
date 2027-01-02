package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
)

// A session's agent is one fact of the record: the agent_id of its one
// session.agent event, keyed sa_<session>. The first one stored decides, and
// nothing writes a second (SetSessionAgent).

// sessionAgentSQL reads a session's agent: one search of events_session_kind.
const sessionAgentSQL = `SELECT json_extract(data, '$.agent_id') FROM events
	WHERE session = ? AND kind = 'session.agent' ORDER BY seq LIMIT 1`

// SessionAgentEventID is the id of a session's session.agent event.
func SessionAgentEventID(session ids.SessionID) string { return "sa_" + string(session) }

// SessionAgent is the agent that answers every turn of session. found is
// false for a session that has none yet: one whose turns so far ran no
// agent, or none at all.
func (s *Store) SessionAgent(session ids.SessionID) (agent ids.AgentID, found bool, err error) {
	return sessionAgent(s.r, session)
}

func sessionAgent(x execer, session ids.SessionID) (ids.AgentID, bool, error) {
	var a sql.NullString
	err := x.QueryRow(sessionAgentSQL, string(session)).Scan(&a)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("store: read session agent: %w", err)
	}
	return ids.AgentID(a.String), a.String != "", nil
}

// sessionAgentsSQL reads every session's agent, oldest event first, so the
// first one stored for a session decides, as sessionAgentSQL reads it.
const sessionAgentsSQL = `SELECT session, json_extract(data, '$.agent_id') FROM events
	WHERE kind = 'session.agent' AND session <> '' ORDER BY seq`

// SessionAgents is every session's agent, by session, in one read: what a
// list of workspaces is filtered by agent with (api's listWorkspaces). A
// session with no agent yet has no entry.
func (s *Store) SessionAgents() (map[ids.SessionID]ids.AgentID, error) {
	rows, err := s.r.Query(sessionAgentsSQL)
	if err != nil {
		return nil, fmt.Errorf("store: read session agents: %w", err)
	}
	defer rows.Close()
	out := map[ids.SessionID]ids.AgentID{}
	for rows.Next() {
		var session string
		var agent sql.NullString
		if err := rows.Scan(&session, &agent); err != nil {
			return nil, fmt.Errorf("store: read session agents: %w", err)
		}
		if _, had := out[ids.SessionID(session)]; !had && agent.String != "" {
			out[ids.SessionID(session)] = ids.AgentID(agent.String)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read session agents: %w", err)
	}
	return out, nil
}

// SetSessionAgent gives session its agent, unless it has one already, and
// answers the agent it has: agent, or the one an earlier call stored. h is
// the agent's harness, kept beside it so a session's row reads both from the
// one event (shell for a command session). The read and the write are one
// step under the write lock, so of two first turns naming different agents
// at once, one decides and the other reads it.
func (s *Store) SetSessionAgent(session ids.SessionID, agent ids.AgentID, h string, now time.Time) (ids.AgentID, error) {
	if session == "" || agent == "" {
		return "", errors.New("store: a session's agent needs a session and an agent")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", ErrClosed
	}
	had, found, err := sessionAgent(s.w, session)
	if err != nil || found {
		return had, err
	}
	if _, _, err := s.appendLocked(event.Event{ID: SessionAgentEventID(session), Kind: event.SessionAgent,
		Time: now.UTC(), Session: string(session), AgentID: agent, Harness: h}); err != nil {
		return "", err
	}
	return agent, nil
}
