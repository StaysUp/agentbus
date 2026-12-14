package jobs

import (
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/settings"
)

// PolicyOf is the policy a turn job runs under: its mode (queue.TurnMode,
// held to its agent's mode when it was made, queue.ModeRefusal). Both of its
// limits are read from it through policy.LimitsOf: the grant its token
// carries (TurnGrant) and the wall the runner sets up around it
// (runner.wallOf). A job that is no turn has no policy AgentBus knows, so it
// may do nothing.
func PolicyOf(j queue.Job) policy.Policy {
	return policy.Of(queue.TurnMode(j.Kind, j.Spec))
}

// TurnGrant is the authority a turn's job gives its token, the one function
// that builds it: the job's owner, its policy (PolicyOf, the same policy
// that sets its wall), its place in its request tree, the agent it runs as,
// and the rules attempt a took at its start. Its classes are FromPolicy of
// the policy, with no exception: a Direct turn holds the person's. Its reach
// is the API's to work out, from the grant alone.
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
