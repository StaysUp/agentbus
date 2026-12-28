package jobs

import (
	"testing"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
)

// 0.6.15 step 2: one function builds a turn's grant from its job, and the
// job's mode is where its edits land.
func TestTurnGrantModeIsTheJobs(t *testing.T) {
	for _, c := range []struct {
		name string
		spec queue.Spec
		mode string
		wall string
	}{
		{"direct", queue.Spec{Folder: "/x"}, settings.ModeDirect, queue.WallCopy},
		{"direct, no box", queue.Spec{Folder: "/x", AgentBox: policy.BoxNone}, settings.ModeDirect, ""},
		{"copy", queue.Spec{Folder: "/x", Isolate: true}, settings.ModeCopy, queue.WallCopy},
		{"worktree", queue.Spec{RepoRef: "fld_0123456789abcdef"}, settings.ModeCopy, queue.WallCopy},
	} {
		j := queue.Job{Kind: queue.KindTurn, Session: "s1", Turn: "t_1", Tree: "s0", Owner: "own_0123456789abcdef", Spec: c.spec,
			Links: queue.Links{Chain: &queue.Chain{Depth: 2}}}
		g := TurnGrant(j)
		if g.Policy.Mode != c.mode || g.Direct() != (c.mode == settings.ModeDirect) {
			t.Errorf("%s: grant policy %q, want %q", c.name, g.Policy.Mode, c.mode)
		}
		if w := queue.WallOf(j.Kind, j.Spec); w != c.wall {
			t.Errorf("%s: wall %q, want %q", c.name, w, c.wall)
		}
		if g.Owner != ids.OwnerID("own_0123456789abcdef") || g.Session != "s1" || g.Turn != "t_1" || g.Root != "s0" || g.Depth != 2 ||
			g.Chain != nil {
			t.Errorf("%s: grant %+v", c.name, g)
		}
	}
	// A job that is no turn gives no mode, so no grant of it is Direct.
	if m := queue.TurnMode(queue.KindApply, queue.Spec{Folder: "/x"}); m != "" {
		t.Errorf("an apply job's mode %q, want none", m)
	}
}

// The queue and the policy name the modes in the same words as settings:
// the folder side, which uses the queue, may not import settings.
func TestModeNamesAgree(t *testing.T) {
	if queue.ModeDirect != settings.ModeDirect || queue.ModeCopy != settings.ModeCopy {
		t.Fatal("queue's and settings' mode names differ")
	}
	if policy.Direct != settings.ModeDirect || policy.Copy != settings.ModeCopy {
		t.Fatal("policy's and settings' mode names differ")
	}
}
