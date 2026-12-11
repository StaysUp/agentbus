package store

import (
	"database/sql"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
)

// What each saved agent spent is one more sum of the session list's fold:
// every event of a turn names the agent answering it (to, stamped by the
// store since 0.6.14, store/identity.go), so a range's sums by agent merge
// with the next range's as a session's do, and no event is read twice.

// AgentSpent is what one saved agent's turns cost, over every session it
// started turns in. A turn on no saved agent (asked by harness name, or a command
// line) names none, so it is in no agent's sum: the agents' sums add up to
// less than the record's when such turns ran.
type AgentSpent struct {
	Turns        int      `json:"turns" doc:"How many of the agent's turns started: the turn.started events that name it, in every session. A turn that ended before it started (failed or canceled while submitted) made no call and is not counted."`
	ModelCalls   int      `json:"model_calls" doc:"How many model calls its turns made: the model.responded events that name it in to."`
	CostUSD      *float64 `json:"cost_usd" doc:"Sums cost_usd over those model.responded events. Null when it is unknown: cost_complete is false and nothing in it has a known cost above $0. Never 0 for an unknown cost."`
	CostComplete bool     `json:"cost_complete" doc:"False when a call lacks a complete cost (no usage, an output count that is a lower bound, or a model with no price), a drop names one of its sessions, or one of its turns was stored before 0.6.14, when events began to name their agent: that turn counts in turns, its calls do not count in cost_usd."`
}

// agentFold is what one range of events says about one agent.
type agentFold struct {
	turns, legacyTurns, calls int
	usageMissing, costMissing int
	outputIncomplete          bool
	cost                      float64
	sessions                  map[string]bool // the sessions its calls and turns are in, for drops
}

func (f *fold) agent(id string) *agentFold {
	x := f.agents[id]
	if x == nil {
		x = &agentFold{sessions: map[string]bool{}}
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
		out.agents[id] = &c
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
	}
}

// spentSQL sums each agent's turns and calls in a range, by session, from the
// agent each event names. A probe starts no turn.
const spentSQL = `SELECT json_extract(data, '$.to'), session,
			SUM(kind = 'turn.started' AND COALESCE(json_extract(data, '$.probe'), 0) = 0),
			SUM(kind = 'model.responded'),
			SUM(kind = 'model.responded' AND COALESCE(json_type(data, '$.usage'), 'null') <> 'object'),
			COALESCE(MAX(kind = 'model.responded' AND json_extract(data, '$.usage.output_incomplete') = 1), 0),
			COALESCE(SUM(CASE WHEN kind = 'model.responded' THEN json_extract(data, '$.cost_usd') END), 0),
			SUM(kind = 'model.responded' AND COALESCE(json_extract(data, '$.cost_complete'), 0) <> 1)
		FROM events
		WHERE ` + inRange + ` AND kind IN ('turn.started', 'model.responded') AND session <> ''
			AND COALESCE(json_extract(data, '$.to'), '') <> ''
		GROUP BY json_extract(data, '$.to'), session`

// legacySpentSQL counts each agent's turns stored before events named their
// agent: a turn.started with agent_id and no to. Their calls name no agent.
const legacySpentSQL = `SELECT json_extract(data, '$.agent_id'), session, COUNT(*)
		FROM events
		WHERE ` + inRange + ` AND kind = 'turn.started' AND session <> ''
			AND COALESCE(json_extract(data, '$.agent_id'), '') <> ''
			AND COALESCE(json_extract(data, '$.to'), '') = ''
		GROUP BY json_extract(data, '$.agent_id'), session`

// foldSpent reads the range's sums by agent into f.
func foldSpent(f *fold, each func(string, func(*sql.Rows) error) error) error {
	if err := each(spentSQL, func(rows *sql.Rows) error {
		var id, session string
		var turns, calls, usageMissing, costMissing int
		var outputIncomplete bool
		var cost float64
		if err := rows.Scan(&id, &session, &turns, &calls, &usageMissing, &outputIncomplete, &cost, &costMissing); err != nil {
			return err
		}
		x := f.agent(id)
		x.turns += turns
		x.calls += calls
		x.usageMissing += usageMissing
		x.costMissing += costMissing
		x.outputIncomplete = x.outputIncomplete || outputIncomplete
		x.cost += cost
		x.sessions[session] = true
		return nil
	}); err != nil {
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
		complete := x.costMissing == 0 && x.usageMissing == 0 && !x.outputIncomplete && x.legacyTurns == 0 && !dropped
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
