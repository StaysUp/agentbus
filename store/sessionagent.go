package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
)

// A session's agent is one fact of the record: the agent_id of its one
// session.agent event, keyed sa_<session>. The first one stored decides, and
// nothing writes a second (SetSessionAgent, MigrateSessionAgents).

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

// SetSessionAgent gives session its agent, unless it has one already, and
// answers the agent it has: agent, or the one an earlier call stored. The
// read and the write are one step under the write lock, so of two first
// turns naming different agents at once, one decides and the other reads it.
func (s *Store) SetSessionAgent(session ids.SessionID, agent ids.AgentID, now time.Time) (ids.AgentID, error) {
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
		Time: now.UTC(), Session: string(session), AgentID: agent}); err != nil {
		return "", err
	}
	return agent, nil
}

// latestTurnAgentsSQL is each session's turn.started that ran an agent, the
// latest last: its saved agent, else its harness.
const latestTurnAgentsSQL = `SELECT session, COALESCE(json_extract(data, '$.agent_id'), ''),
		COALESCE(json_extract(data, '$.agent'), '') FROM events
	WHERE kind = 'turn.started' AND session <> '' ORDER BY seq`

// MigrateSessionAgents gives every session from before 0.6.14 that has no
// agent the agent of its latest turn that ran one: its saved agent, or the
// harness a turn named alone (as a default agent's id is). A turn of a
// harness with no model (a command line) is no agent's. It writes one
// session.agent per such session, keyed sa_<session>, and nothing else, so a
// second start finds every session done and writes nothing. It answers how
// many it wrote.
func (s *Store) MigrateSessionAgents(now time.Time) (int, error) {
	rows, err := s.r.Query(latestTurnAgentsSQL)
	if err != nil {
		return 0, fmt.Errorf("store: migrate session agents: %w", err)
	}
	latest := map[ids.SessionID]ids.AgentID{}
	var order []ids.SessionID
	for rows.Next() {
		var session, agentID, name string
		if err := rows.Scan(&session, &agentID, &name); err != nil {
			rows.Close()
			return 0, fmt.Errorf("store: migrate session agents: %w", err)
		}
		agent := ids.AgentID(agentID)
		if agent == "" {
			if h, ok := harness.Get(name); !ok || h.Info().NoModel {
				continue
			}
			agent = ids.AgentID(name)
		} else if h, ok := harness.Get(name); ok && h.Info().NoModel {
			continue
		}
		if _, seen := latest[ids.SessionID(session)]; !seen {
			order = append(order, ids.SessionID(session))
		}
		latest[ids.SessionID(session)] = agent
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, fmt.Errorf("store: migrate session agents: %w", err)
	}
	rows.Close()
	n := 0
	for _, session := range order {
		_, found, err := s.SessionAgent(session)
		if err != nil {
			return n, err
		}
		if found {
			continue
		}
		if got, err := s.SetSessionAgent(session, latest[session], now); err != nil {
			return n, err
		} else if got == latest[session] {
			n++
		}
	}
	return n, nil
}
