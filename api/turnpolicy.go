package api

// startTurn is decided on the turn's agent alone, with the asker's key
// (DESIGN_policy.md, section 5): once the agent is known, so a follow-up turn
// that names none is decided on its session's. What the turn then does is
// decided by the key it acts with.

import (
	"net/http"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

// agentNamed is the object a line names agent ag by: Agent::<name>, or, for a
// turn named by harness alone (no saved agent), its id or harness.
func agentNamed(ag agents.Agent) string {
	name := ag.Name
	if name == "" {
		name = string(ag.ID)
	}
	if name == "" {
		name = ag.Harness
	}
	return policy.Named(policy.Agent, name)
}

// decideTurn decides a turn of ag for c. It has answered when it says no.
//
// A command line is no agent's, so it is no startTurn on one: the person's is
// runShell, and a turn's (run_command) is runCommand in session, or in one
// not made yet for "". An agent whose key forbids startTurn except on its
// reviewer still runs its tests.
func (c *caller) decideTurn(a *API, w http.ResponseWriter, session string, ag agents.Agent) bool {
	h, ok := harness.Get(ag.Harness)
	switch {
	case !ok || !h.Info().NoModel:
		return c.decide(a, w, "startTurn", agentNamed(ag))
	case c.Turn == "":
		return c.decide(a, w, "runShell", "")
	case session == "":
		return c.decide(a, w, "runCommand", policy.New(policy.Session))
	}
	return c.decideIn(a, w, "runCommand", session)
}

// withAgent fills spec's agent fields from ag, as the job is made: its
// harness, access, mode, box and home.
func (a *API) withAgent(spec *queue.Spec, ag agents.Agent) {
	spec.Harness, spec.AgentID, spec.Access, spec.KeyEnv, spec.AgentMode, spec.AgentBox, spec.AgentHome = ag.Harness, ag.ID, ag.Access, ag.KeyEnv, ag.Mode, ag.Box, ag.Home
}
