package jobs

import (
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
)

// PolicyOf is the mode a turn job runs under (queue.TurnMode, held to its
// agent's mode when it was made, queue.ModeRefusal). Where its token reaches
// (TurnGrant) is read from it, through policy.LimitsOf; the box is not
// (queue.WallOf). What its token
// may do is its key's chain's, and its mode's (policy.Under).
func PolicyOf(j queue.Job) policy.Policy {
	return policy.Of(queue.TurnMode(j.Kind, j.Spec))
}

// TurnGrant is the authority a turn's job gives its token, the one function
// that builds it: the job's owner, its mode (PolicyOf), its place in its request tree and the agent it runs as. Its chain (queue.Chain) and its reach are the API's to work out at its door.
func TurnGrant(j queue.Job) run.Grant {
	g := run.Grant{Owner: j.Owner, Session: j.Session, Turn: j.Turn, Root: j.Tree, Policy: PolicyOf(j),
		Agent: j.Spec.AgentID, Harness: j.Spec.Harness}
	if c := j.Links.Chain; c != nil {
		g.Depth = c.Depth
	}
	return run.ForTurn(g)
}
