package queue

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/policy"
)

// The key tree holds an ended key too, and the first root, whose is what was made before
// a key was recorded.
func TestKeyTreeHoldsEndedKeys(t *testing.T) {
	q := keysQueue(t)
	root := testRoot(t, q)
	mid, err := q.CreateKey(DefaultTeam, "mid", policy.Spec{}, byRef(root.ID), "h-mid", time.Unix(1_800_000_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	low, err := q.CreateKey(DefaultTeam, "low", policy.Spec{}, byRef(mid.ID), "h-low", time.Unix(1_800_000_001, 0))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.RevokeKey(DefaultTeam, mid.ID); err != nil {
		t.Fatal(err)
	}
	tree, err := q.KeyTree(DefaultTeam)
	if err != nil {
		t.Fatal(err)
	}
	if up := tree.Up(low.ID); !slices.Equal(up, []string{low.ID, mid.ID, root.ID}) || tree.By(low.ID) != mid.ID || tree.First != root.ID || tree.Up("key_none") != nil {
		t.Errorf("up %v, by %s, first %s", up, tree.By(low.ID), tree.First)
	}
}

// An on delivers to an agent only as the key that registered it sees the agent: its own
// maker's, another of the maker of its own agent, or one a key above shares, by a line with
// an on.
func TestAnOnStartsOnlyAnAgentItsKeySees(t *testing.T) {
	q := keysQueue(t) // its agent claude is the root's
	root := testRoot(t, q)
	bob, err := q.CreateKey(DefaultTeam, "bob", policy.Spec{}, byRef(root.ID), "h-bob", time.Unix(1_800_000_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	may := func(key string) string {
		t.Helper()
		why, err := q.onMayStart(DefaultTeam, Maker{Key: key}, Spec{AgentID: "claude", AgentName: "claude"})
		if err != nil {
			t.Fatal(err)
		}
		return why
	}
	if why := may(root.ID); why != "" {
		t.Errorf("the root: %s", why)
	}
	if may(bob.ID) == "" {
		t.Error("a key below starts an agent nobody shared with it")
	}
	agent := func(id string, by Key) string {
		t.Helper()
		key, err := q.AddAgent(id, json.RawMessage(`{"id":"`+id+`"}`), policy.Spec{}, agentrow.Change{Asker: byRef(by.ID), Keys: []string{id}})
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	roots, bobs := agent("a_roots", root), agent("a_bobs", bob)
	if why := may(roots); why != "" {
		t.Errorf("another agent of its maker: %s", why)
	}
	if may(bobs) == "" {
		t.Error("an agent of a key below starts one of the key above its maker")
	}
	onTree := policy.Spec{Allow: []policy.Rule{{Action: "startTurn", On: "Tree::" + root.ID}}}
	org, err := q.CreateKey(DefaultTeam, "org", onTree, byRef(root.ID), "h-org", time.Unix(1_800_000_001, 0))
	if err != nil {
		t.Fatal(err)
	}
	if why := may(org.ID); why != "" {
		t.Errorf("a key with a line on the root's tree: %s", why)
	}
	tree, err := q.KeyTree(DefaultTeam)
	if err != nil {
		t.Fatal(err)
	}
	if got := tree.Agents(root.ID); !slices.Contains(got, roots) || slices.Contains(got, bobs) || slices.Contains(got, bob.ID) || tree.Agents("") != nil {
		t.Errorf("the root's agents are %v", got)
	}
	lines := policy.Root()
	lines.Allow = append(lines.Allow, policy.Rule{Action: "startTurn", On: "Agent::claude"})
	if _, err := q.UpdateKey(DefaultTeam, root.ID, byRef(root.ID), root.Version, policyChange(lines), nil, time.Unix(1_800_000_002, 0)); err != nil {
		t.Fatal(err)
	}
	if why := may(bob.ID); why != "" {
		t.Errorf("once the root shares it: %s", why)
	}
}
