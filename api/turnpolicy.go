package api

// What a request for a turn does, said once (turnAct): it starts an agent, or it runs a
// command line. Both the session it goes on in and what it runs are asked for that one
// act, with the asker's key: a turn of an agent on that agent, once it is known, so a
// follow-up turn that names none is decided on its session's. What the turn then does
// is decided by the key it acts with (DESIGN_policy.md, section 5).

import (
	"net/http"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

// turnAct is what a turn does, by its action.
type turnAct struct{ do string }

// turnDoes is the act of a turn that names agent, "" for the session's own. A command
// line is no agent's, so it is no startTurn on one: the person's is runShell, and a
// turn's (run_command) is runCommand. An agent whose key forbids startTurn except on its
// reviewer still runs its tests.
func (c *caller) turnDoes(agent ids.AgentID) turnAct {
	switch {
	case !agents.IsCommand(string(agent)):
		return turnAct{"startTurn"}
	case c.Turn == "":
		return turnAct{"runShell"}
	}
	return turnAct{"runCommand"}
}

// asks is what the act asks beside its session, for a turn of agent in session, or in
// one not made yet for "". The door asks it (decideTurn), and so does the add of an
// automation that starts by itself, for each turn its steps start (needsOf).
func (t turnAct) asks(c *caller, session string, agent ids.AgentID) question {
	q := question{do: t.do}
	switch {
	case t.do == "startTurn":
		q.of = c.agent(agent)
	case t.do == "runCommand" && session == "":
		q.of = fresh(policy.Session)
	case t.do == "runCommand":
		q.of = c.session(session)
	}
	return q
}

// sendsIn says c may do a turn's act in session, or has answered why not. It is asked
// before anything is said of the session, and again with the rest (decideTurn).
func (c *caller) sendsIn(a *API, w http.ResponseWriter, t turnAct, session string) bool {
	return c.decidesIn(a, w, t.do, noSuchSession, session)
}

// decideTurn decides a turn of agent for c, in session and of what it runs, "" for a
// session not made yet. It has answered when it says no.
func (c *caller) decideTurn(a *API, w http.ResponseWriter, session string, agent ids.AgentID) bool {
	t := c.turnDoes(agent)
	return (session == "" || c.sendsIn(a, w, t, session)) && c.decideAsk(a, w, t.asks(c, session, agent))
}

// withAgent fills spec's agent fields from ag, as the job is made: its
// harness, access, mode, home and login.
func (a *API) withAgent(spec *queue.Spec, ag agents.Agent) {
	model := spec.AgentModel // the caller's to say: a turn may name its own
	spec.RunsOn(AgentSpec(ag))
	spec.AgentModel = model
}

// AgentSpec is what a turn's spec holds of ag, the saved agent it runs on: the one
// place that says it, for a turn a caller asks for and for one AgentBus queues
// itself (queue.AgentOf).
func AgentSpec(ag agents.Agent) queue.Spec {
	return queue.Spec{Harness: ag.Harness, AgentID: ag.ID, AgentName: ag.Name, Access: ag.Access, KeyEnv: ag.KeyEnv, AgentModel: ag.Model,
		AgentMode: ag.Mode, AgentHome: ag.Home, AgentLogin: ag.Login}
}
