package store

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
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

// latestTurnAgentsSQL is each session's turn.started that ran an agent, the
// latest last: its saved agent, else its harness. It reads those in a seq
// range, through events_kind.
const latestTurnAgentsSQL = `SELECT session, COALESCE(json_extract(data, '$.agent_id'), ''),
		COALESCE(json_extract(data, '$.agent'), '') FROM events
	WHERE kind = 'turn.started' AND session <> '' AND seq > ? AND seq <= ? ORDER BY seq`

// MigrateSessionAgents gives every session from before 0.6.14 that has no
// agent the agent of its latest turn that ran one: its saved agent, or the
// harness a turn named alone (as a default agent's id is). A turn of a
// harness with no model (a command line) is no agent's. It writes one
// session.agent per such session, keyed sa_<session>, and nothing else, so a
// second start finds every session done and writes nothing. It answers how
// many it wrote.
//
// It reads the turns from where its last run ended (the meta key
// session_agents_seq): a session with no turn since then has the same latest
// turn that run read. Reading every turn.started on every start took 0.28 s
// at 10,000 turns (0.7.0; TestMigrationsReadOnlyNewEvents).
func (s *Store) MigrateSessionAgents(now time.Time) (int, error) {
	from, err := s.migratedTo(sessionAgentsSeq)
	if err != nil {
		return 0, err
	}
	hi := s.Last()
	rows, err := s.r.Query(latestTurnAgentsSQL, from, hi)
	if err != nil {
		return 0, fmt.Errorf("store: migrate session agents: %w", err)
	}
	latest := map[ids.SessionID]ids.AgentID{}
	harnessOf := map[ids.SessionID]string{}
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
		harnessOf[ids.SessionID(session)] = name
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
		if got, err := s.SetSessionAgent(session, latest[session], harnessOf[session], now); err != nil {
			return n, err
		} else if got == latest[session] {
			n++
		}
	}
	return n, s.markMigratedTo(sessionAgentsSeq, hi)
}

// sessionAgentsSeq is the meta key that holds the seq MigrateSessionAgents
// last read the record to.
const sessionAgentsSeq = "session_agents_seq"

// commandSessionsDone is the meta key that marks MigrateCommandSessions done.
const commandSessionsDone = "command_sessions"

// firstTurnsSQL is each session's first turn.started that names a harness,
// with its harness and saved agent.
const firstTurnsSQL = `SELECT session, json_extract(data, '$.agent'),
		COALESCE(json_extract(data, '$.agent_id'), ''), MIN(seq) FROM events
	WHERE kind = 'turn.started' AND COALESCE(json_extract(data, '$.agent'), '') <> ''
		AND session <> '' GROUP BY session`

// MigrateCommandSessions gives agent shell, once, to every command session
// from before 0.6.15: a store's first open from 0.6.15 on. Before 0.6.15 a
// command line gave its session no agent, so a command session's row read
// empty. A command session is one an agent's turn asked for (run_command)
// whose first turn ran a command. It writes nothing else: a person's chat
// whose turns so far are only ! lines, and a record from before 0.6.10 whose
// turns name no agent, stay without one, and a first agent's turn sets it,
// so no message accepted before is refused. MigrateSessionAgents ran first.
// The meta key command_sessions marks it done, so a session made after it is
// never read from its turns: from 0.6.15 a session's agent is set when it
// is made (POST /api/v0/sessions agent) or by its first agent's turn. It
// answers how many it wrote.
func (s *Store) MigrateCommandSessions(now time.Time) (int, error) {
	var done int
	if err := s.r.QueryRow(`SELECT COUNT(*) FROM meta WHERE key = ?`, commandSessionsDone).Scan(&done); err != nil {
		return 0, fmt.Errorf("store: migrate command sessions: %w", err)
	}
	if done > 0 {
		return 0, nil
	}
	rows, err := s.r.Query(firstTurnsSQL)
	if err != nil {
		return 0, fmt.Errorf("store: migrate command sessions: %w", err)
	}
	type first struct {
		session    ids.SessionID
		h, agentID string
	}
	var firsts []first
	for rows.Next() {
		var f first
		var seq int64
		if err := rows.Scan(&f.session, &f.h, &f.agentID, &seq); err != nil {
			rows.Close()
			return 0, fmt.Errorf("store: migrate command sessions: %w", err)
		}
		firsts = append(firsts, f)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, fmt.Errorf("store: migrate command sessions: %w", err)
	}
	rows.Close()
	n := 0
	for _, f := range firsts {
		if h, ok := harness.Get(f.h); !ok || !h.Info().NoModel {
			continue // an agent's turn first: not a command session
		}
		agent := ids.AgentID(f.h)
		_, found, err := s.SessionAgent(f.session)
		if err != nil {
			return n, err
		}
		if found {
			continue
		}
		// A person's chat whose only turns so far are ! lines is no command
		// session: only one an agent's turn asked for is (run_command).
		asked, err := s.askedSession(f.session)
		if err != nil {
			return n, err
		}
		if !asked {
			continue
		}
		if got, err := s.SetSessionAgent(f.session, agent, f.h, now); err != nil {
			return n, err
		} else if got == agent {
			n++
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return n, ErrClosed
	}
	if _, err := s.w.Exec(`INSERT INTO meta(key, value) VALUES(?, '1') ON CONFLICT DO NOTHING`, commandSessionsDone); err != nil {
		return n, fmt.Errorf("store: migrate command sessions: %w", err)
	}
	return n, nil
}

// askedSession says an agent's turn asked for session: its session.created
// names the session that opened it (a turn token made it, as run_command's
// program does), or its first turn.started has origin asked. A session the
// person opened has neither.
func (s *Store) askedSession(session ids.SessionID) (bool, error) {
	var n int
	err := s.r.QueryRow(`SELECT
		(SELECT COUNT(*) FROM events WHERE session = ?1 AND kind = 'session.created'
			AND COALESCE(json_extract(data, '$.origin.session'), '') <> '')
		+ (SELECT COUNT(*) FROM (SELECT json_extract(data, '$.origin.kind') AS k FROM events
			WHERE session = ?1 AND kind = 'turn.started' ORDER BY seq LIMIT 1) WHERE k = 'asked')`,
		string(session)).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("store: migrate command sessions: %w", err)
	}
	return n > 0, nil
}

// agentSessionsSQL is every session that has an agent, with the seq of its
// newest event: how recently it was used. A session.agent event is not use:
// the 0.6.14 upgrade wrote one per session in the order of their first
// turns, so it would make the session bound last read as used last.
const agentSessionsSQL = `SELECT json_extract(a.data, '$.agent_id'), a.session,
		(SELECT MAX(e.seq) FROM events e WHERE e.session = a.session AND e.kind <> 'session.agent') FROM events a
	WHERE a.kind = 'session.agent' AND a.session <> ''`

// LatestSessionModes is each agent's latest session's mode, for the 0.6.15
// upgrade that moves the mode onto the agent (agents.Store.GiveModes). An
// agent's latest session is the one of its sessions whose newest event is
// newest; its mode is its workspace's (Workspace.Mode, which reads a
// workspace.created from before 0.6.14 too). A session whose workspace the
// record does not hold is passed over for the agent's next latest. An agent
// with no session is not in the map.
func (s *Store) LatestSessionModes() (map[ids.AgentID]string, error) {
	rows, err := s.r.Query(agentSessionsSQL)
	if err != nil {
		return nil, fmt.Errorf("store: read agents' sessions: %w", err)
	}
	type used struct {
		session ids.SessionID
		last    int64
	}
	byAgent := map[ids.AgentID][]used{}
	for rows.Next() {
		var agent, session sql.NullString
		var last sql.NullInt64
		if err := rows.Scan(&agent, &session, &last); err != nil {
			rows.Close()
			return nil, fmt.Errorf("store: read agents' sessions: %w", err)
		}
		if agent.String == "" {
			continue
		}
		// shell is no saved agent and has no mode: a command session's
		// session.agent names it, never the agent whose turn asked for it.
		if h, ok := harness.Get(agent.String); ok && h.Info().NoModel {
			continue
		}
		id := ids.AgentID(agent.String)
		byAgent[id] = append(byAgent[id], used{ids.SessionID(session.String), last.Int64})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("store: read agents' sessions: %w", err)
	}
	rows.Close()
	out := map[ids.AgentID]string{}
	for agent, list := range byAgent {
		sort.Slice(list, func(i, j int) bool { return list[i].last > list[j].last })
		for _, u := range list {
			ws, found, err := s.WorkspaceOf(u.session)
			if err != nil {
				return nil, err
			}
			if !found {
				continue
			}
			w, found, err := s.Workspace(ws)
			if err != nil {
				return nil, err
			}
			if !found {
				continue
			}
			out[agent] = w.Mode
			break
		}
	}
	return out, nil
}
