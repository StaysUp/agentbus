package jobs

import (
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/settings"
)

// PolicyOf is the mode a turn job runs under (queue.TurnMode, held to its
// agent's mode when it was made, queue.ModeRefusal). Both of its limits are
// read from it through policy.LimitsOf: where its token reaches (TurnGrant)
// and the wall the runner sets up around it (runner.wallOf). What its token
// may do is its key's chain's, and its mode's (policy.Under).
func PolicyOf(j queue.Job) policy.Policy {
	return policy.Of(queue.TurnMode(j.Kind, j.Spec))
}

// TurnGrant is the authority a turn's job gives its token, the one function
// that builds it: the job's owner, its mode (PolicyOf, the same mode that
// sets its wall), its place in its request tree, the agent it runs as, and the rules attempt a
// took at its start. Its chain (queue.Chain) and its reach are the API's to work out at its door.
func TurnGrant(j queue.Job, a queue.Attempt) run.Grant {
	g := run.Grant{Owner: j.Owner, Session: j.Session, Turn: j.Turn, Root: j.Tree, Policy: PolicyOf(j),
		Agent: j.Spec.AgentID, Harness: j.Spec.Harness, Rules: settings.Version(a.Rules)}
	if a.Started != nil {
		g.RulesAt = *a.Started
	}
	if c := j.Links.Chain; c != nil {
		g.Depth = c.Depth
	}
	return run.ForTurn(g)
}
