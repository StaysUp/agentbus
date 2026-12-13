package jobs

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
)

// A turn's token carries the identity it acts with (0.6.14 step 6): the
// saved agent its turn runs as, and for whom, the owner, both read from
// control's job (jobs.TurnGrant, 0.6.15). A turn named by harness alone
// carries no agent.
func TestTurnTokenCarriesTheAgent(t *testing.T) {
	const owner ids.OwnerID = "own_0123456789abcdef"
	q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), nil, owner)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	s, err := New(Config{Queue: q, TurnKeys: TurnKeysOf(mainTok), EnrollToken: enrollTok})
	if err != nil {
		t.Fatal(err)
	}
	rn, err := q.RegisterRunner(queue.DefaultTeam, "r", nil, queue.HashToken("tok"), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		agent ids.AgentID
	}{
		{"a saved agent's turn", "ag_0123456789abcdef"},
		{"a turn named by harness alone", ""},
	} {
		if _, _, err := q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", AgentID: c.agent, Folder: "/x", Prompt: "hi"}, queue.Links{}); err != nil {
			t.Fatal(err)
		}
		_, a, ok, _, err := q.Take(rn.ID, 30*time.Second, queue.LaneInteractive)
		if err != nil || !ok {
			t.Fatalf("%s: take: %v %v", c.name, ok, err)
		}
		if _, _, err := q.Start(rn.ID, a.ID, a.Number, 30*time.Second); err != nil {
			t.Fatal(err)
		}
		g, live := s.TurnGrant(s.mint(rn.ID, a.ID, a.Number))
		if !live || g.Agent != c.agent || g.Owner != owner || g.Actions != wantActions(g.Policy.Mode) || g.Reach != nil {
			t.Fatalf("%s: live %v, agent %q, want %q, owner %q, actions %v", c.name, live, g.Agent, c.agent, g.Owner, g.Actions)
		}
		// The job is in the folder as it is: a Direct turn.
		if g.Policy.Mode != settings.ModeDirect {
			t.Fatalf("%s: mode %q, want direct", c.name, g.Policy.Mode)
		}
		if _, err := q.End(rn.ID, a.ID, a.Number, queue.Finish{Status: queue.Finished}); err != nil {
			t.Fatal(err)
		}
	}
}
