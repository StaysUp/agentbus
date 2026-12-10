package jobs

import (
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/settings"
)

// TurnGrant is the authority a turn's job gives its token, the one function
// that builds it: the job's owner, the turn's mode (queue.TurnMode, the same
// rule that sets its wall and its rules), its place in its request tree, the
// agent it runs as, and the rules attempt a took at its start. What the mode
// lets the grant do is the API's to work out (its reach, and whether it may
// apply), from the grant alone.
func TurnGrant(j queue.Job, a queue.Attempt) run.Grant {
	g := run.Grant{Owner: j.Owner, Session: j.Session, Turn: j.Turn, Root: j.Tree, Mode: queue.TurnMode(j.Kind, j.Spec),
		Agent: j.Spec.AgentID, Harness: j.Spec.Harness, Rules: settings.Version(a.Rules)}
	if a.Started != nil {
		g.RulesAt = *a.Started
	}
	if c := j.Links.Chain; c != nil {
		g.Depth = c.Depth
	}
	return run.ForTurn(g)
}
