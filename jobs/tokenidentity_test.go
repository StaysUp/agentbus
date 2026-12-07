package jobs

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
)

// A turn's token carries the identity it acts with (0.6.14 step 6): the
// saved agent its turn runs as, read from control's job, and for whom, the
// record's owner, which the door sets (run.ForTurn). A turn named by harness
// alone carries no agent.
func TestTurnTokenCarriesTheAgent(t *testing.T) {
	q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	s, err := New(Config{Queue: q, Token: mainTok, EnrollToken: enrollTok})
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
		if !live || g.Agent != c.agent {
			t.Fatalf("%s: live %v, agent %q, want %q", c.name, live, g.Agent, c.agent)
		}
		if f := run.ForTurn(g, "own_0123456789abcdef"); f.Agent != c.agent || f.Owner != "own_0123456789abcdef" {
			t.Fatalf("%s: at the door: agent %q, owner %q", c.name, f.Agent, f.Owner)
		}
		if _, err := q.End(rn.ID, a.ID, a.Number, queue.Finish{Status: queue.Finished}); err != nil {
			t.Fatal(err)
		}
	}
}
