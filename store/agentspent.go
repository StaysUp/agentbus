package store

import (
	"database/sql"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
)

// What each saved agent spent is one more sum of the session list's fold:
// every event of a turn names the agent answering it (to, stamped by the
// store since 0.6.14, store/identity.go), so a range's sums by agent merge
// with the next range's as a session's do, and no event is read twice. A
// call stored before 0.6.14 names no agent; its turn's start does, in
// agent_id, so the call is tied to the agent through its session and turn
// (legacyCallsSQL), as identify ties a new event to its seed.

// AgentSpent is what one saved agent's turns cost, over every session it
// started turns in. A turn on no saved agent (asked by harness name, or a command
// line) names none, so it is in no agent's sum: the agents' sums add up to
// less than the record's when such turns ran.
type AgentSpent struct {
	Turns        int      `json:"turns" doc:"How many of the agent's turns started: the turn.started events that name it, in every session. A turn that ended before it started (failed or canceled while submitted) made no call and is not counted."`
	ModelCalls   int      `json:"model_calls" doc:"How many model calls its turns made: the model.responded events that name it in to, and those stored before 0.6.14 whose turn's turn.started names it in agent_id."`
	CostUSD      *float64 `json:"cost_usd" doc:"Sums cost_usd over those model.responded events. Null when it is unknown: cost_complete is false and nothing in it has a known cost above $0. Never 0 for an unknown cost."`
	CostComplete bool     `json:"cost_complete" doc:"False when a call lacks a complete cost (no usage, an output count that is a lower bound, or a model with no price), a drop names one of its sessions, or a call stored before 0.6.14 (when events began to name their agent) in a session where it started turns then cannot be tied to a turn's start. A call from before 0.6.14 that can is the agent of that start's, and counts in model_calls and cost_usd."`
}

// agentFold is what one range of events says about one agent.
type agentFold struct {
	turns, legacyTurns, calls int
	usageMissing, costMissing int
	outputIncomplete          bool
	cost                      float64
	sessions                  map[string]bool // the sessions its calls and turns are in, for drops
	legacy                    map[string]bool // the sessions it started turns in before 0.6.14
}

func (f *fold) agent(id string) *agentFold {
	x := f.agents[id]
	if x == nil {
		x = &agentFold{sessions: map[string]bool{}, legacy: map[string]bool{}}
		f.agents[id] = x
	}
	return x
}

// mergeAgents adds g's agents into out, which holds a copy of f's.
func mergeAgents(out, f, g *fold) {
	for id, x := range f.agents {
		c := *x
		c.sessions = make(map[string]bool, len(x.sessions))
		for s := range x.sessions {
			c.sessions[s] = true
		}
		c.legacy = make(map[string]bool, len(x.legacy))
		for s := range x.legacy {
			c.legacy[s] = true
		}
		out.agents[id] = &c
	}
	for s := range f.untied {
		out.untied[s] = true
	}
	for s := range g.untied {
		out.untied[s] = true
	}
	for id, y := range g.agents {
		x := out.agent(id)
		x.turns += y.turns
		x.legacyTurns += y.legacyTurns
		x.calls += y.calls
		x.usageMissing += y.usageMissing
		x.costMissing += y.costMissing
		x.outputIncomplete = x.outputIncomplete || y.outputIncomplete
		x.cost += y.cost
		for s := range y.sessions {
			x.sessions[s] = true
		}
		for s := range y.legacy {
			x.legacy[s] = true
		}
	}
}

// Each of the queries below takes the few small fields it adds up out of an
// event's data first, in fields, which is materialized: the grouping then
// sorts those values and never the events' whole bodies, a reply's JSON
// among them (as turnTotalsSQL does; TestAgentSpentSortsNoBodies).

// spentSQL sums each agent's turns and calls in a range, by session, from the
// agent each event names. A probe starts no turn.
const spentSQL = `WITH fields AS MATERIALIZED (SELECT json_extract(data, '$.to') AS agent, session, kind,
			CASE WHEN kind = 'turn.started' THEN COALESCE(json_extract(data, '$.probe'), 0) END AS probe,
			CASE WHEN kind = 'model.responded' THEN COALESCE(json_type(data, '$.usage'), 'null') END AS usage_type,
			CASE WHEN kind = 'model.responded' THEN json_extract(data, '$.usage.output_incomplete') END AS output_incomplete,
			CASE WHEN kind = 'model.responded' THEN json_extract(data, '$.cost_usd') END AS cost_usd,
			CASE WHEN kind = 'model.responded' THEN COALESCE(json_extract(data, '$.cost_complete'), 0) END AS cost_complete
		FROM events
		WHERE ` + inRange + ` AND kind IN ('turn.started', 'model.responded') AND session <> ''
			AND COALESCE(json_extract(data, '$.to'), '') <> '')
	SELECT agent, session,
			SUM(kind = 'turn.started' AND probe = 0),
			SUM(kind = 'model.responded'),
			SUM(kind = 'model.responded' AND usage_type <> 'object'),
			COALESCE(MAX(kind = 'model.responded' AND output_incomplete = 1), 0),
			COALESCE(SUM(cost_usd), 0),
			SUM(kind = 'model.responded' AND cost_complete <> 1)
		FROM fields
		GROUP BY agent, session`

// legacySpentSQL counts each agent's turns stored before events named their
// agent: a turn.started with agent_id and no to.
const legacySpentSQL = `WITH fields AS MATERIALIZED (SELECT json_extract(data, '$.agent_id') AS agent, session
		FROM events
		WHERE ` + inRange + ` AND kind = 'turn.started' AND session <> ''
			AND COALESCE(json_extract(data, '$.agent_id'), '') <> ''
			AND COALESCE(json_extract(data, '$.to'), '') = '')
	SELECT agent, session, COUNT(*) FROM fields GROUP BY agent, session`

// legacyCallsSQL sums the calls in a range that name no agent, by the agent
// their turn's start names in agent_id: the turn, or for a probe its run,
// within the call's session, the tie identify makes for a new event
// (store/identity.go). The start is read through events_turn_kind, one seek
// a call, and may be before the range: it was stored before the call. An
// agent of ” is a start that names none (a turn asked by harness name),
// in no agent's sum; a NULL one is a call no start can be found for, which
// makes every agent that started turns of its session before 0.6.14
// incomplete (fold.untied).
const legacyCallsSQL = `WITH fields AS MATERIALIZED (SELECT e.session,
			(SELECT COALESCE(json_extract(s.data, '$.agent_id'), '') FROM events s INDEXED BY events_turn_kind
				WHERE s.session = e.session AND s.turn <> ''
					AND s.turn = CASE WHEN e.turn <> '' THEN e.turn ELSE COALESCE(json_extract(e.data, '$.run'), '') END
					AND s.kind = 'turn.started'
				ORDER BY s.seq LIMIT 1) AS agent,
			COALESCE(json_type(e.data, '$.usage'), 'null') AS usage_type,
			json_extract(e.data, '$.usage.output_incomplete') AS output_incomplete,
			json_extract(e.data, '$.cost_usd') AS cost_usd,
			COALESCE(json_extract(e.data, '$.cost_complete'), 0) AS cost_complete
		FROM events e
		WHERE ` + inRange + ` AND e.kind = 'model.responded' AND e.session <> ''
			AND COALESCE(json_extract(e.data, '$.to'), '') = '')
	SELECT agent, session,
			COUNT(*),
			SUM(usage_type <> 'object'),
			COALESCE(MAX(output_incomplete = 1), 0),
			COALESCE(SUM(cost_usd), 0),
			SUM(cost_complete <> 1)
		FROM fields
		WHERE agent IS NULL OR agent <> ''
		GROUP BY agent, session`

// foldSpent reads the range's sums by agent into f.
func foldSpent(f *fold, each func(string, func(*sql.Rows) error) error) error {
	calls := func(legacy bool) func(*sql.Rows) error {
		return func(rows *sql.Rows) error {
			var id sql.NullString
			var session string
			var turns, calls, usageMissing, costMissing int
			var outputIncomplete bool
			var cost float64
			dest := []any{&id, &session, &turns, &calls, &usageMissing, &outputIncomplete, &cost, &costMissing}
			if legacy {
				dest = append(dest[:2], dest[3:]...) // no turns: legacySpentSQL counts those
			}
			if err := rows.Scan(dest...); err != nil {
				return err
			}
			if !id.Valid {
				f.untied[session] = true
				return nil
			}
			x := f.agent(id.String)
			x.turns += turns
			x.calls += calls
			x.usageMissing += usageMissing
			x.costMissing += costMissing
			x.outputIncomplete = x.outputIncomplete || outputIncomplete
			x.cost += cost
			x.sessions[session] = true
			return nil
		}
	}
	if err := each(spentSQL, calls(false)); err != nil {
		return err
	}
	if err := each(legacyCallsSQL, calls(true)); err != nil {
		return err
	}
	return each(legacySpentSQL, func(rows *sql.Rows) error {
		var id, session string
		var turns int
		if err := rows.Scan(&id, &session, &turns); err != nil {
			return err
		}
		x := f.agent(id)
		x.legacyTurns += turns
		x.sessions[session] = true
		x.legacy[session] = true
		return nil
	})
}

// spent is what each agent f knows of spent, as a Snapshot carries it.
func (f *fold) spent() map[ids.AgentID]AgentSpent {
	out := make(map[ids.AgentID]AgentSpent, len(f.agents))
	for id, x := range f.agents {
		dropped := f.dropAll
		for s := range x.sessions {
			dropped = dropped || f.dropped[s]
		}
		untied := false
		for s := range x.legacy {
			untied = untied || f.untied[s]
		}
		complete := x.costMissing == 0 && x.usageMissing == 0 && !x.outputIncomplete && !untied && !dropped
		out[ids.AgentID(id)] = AgentSpent{Turns: x.turns + x.legacyTurns, ModelCalls: x.calls,
			CostUSD: event.KnownCost(x.cost, complete), CostComplete: complete}
	}
	return out
}

// Spent is what the agent named spent, as of the snapshot's seq. An agent the
// record names nowhere spent nothing: no turns, and a complete $0.
func (s Snapshot) Spent(agent ids.AgentID) AgentSpent {
	if x, ok := s.spent[agent]; ok {
		return x
	}
	return AgentSpent{CostUSD: event.KnownCost(0, true), CostComplete: true}
}
