package jobs

import (
	"testing"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/settings"
)

// 0.6.15 step 2: one function builds a turn's grant from its job, and the
// job's mode decides it. The grant's mode is the same mode the job's wall and
// rules are read from (queue.TurnMode), so a turn can never hold a Direct
// grant behind a Copy wall, or the reverse. Whether it may apply follows from
// that mode alone (settings.MayApply).
func TestTurnGrantModeIsTheJobs(t *testing.T) {
	on := true
	switchOn := settings.DefaultPolicy()
	switchOn.AgentAPI.Apply = &on
	for _, c := range []struct {
		name      string
		spec      queue.Spec
		mode      string
		wall      string
		rules     bool
		mayApply  bool // a copy its session did not make, with the switch on
		madeApply bool // a copy its session made, with the switch off
	}{
		{"direct", queue.Spec{Folder: "/x"}, settings.ModeDirect, "", false, true, true},
		{"copy", queue.Spec{Folder: "/x", Isolate: true}, settings.ModeCopy, queue.WallCopy, false, false, false},
		{"sandbox", queue.Spec{Folder: "/x", Isolate: true, Mode: queue.ModeSandbox}, settings.ModeSandbox, queue.WallSandbox, true, false, false},
		{"worktree", queue.Spec{RepoRef: "fld_0123456789abcdef"}, settings.ModeCopy, queue.WallCopy, false, false, false},
	} {
		j := queue.Job{Kind: queue.KindTurn, Session: "s1", Turn: "t_1", Tree: "s0", Owner: "own_0123456789abcdef", Spec: c.spec,
			Links: queue.Links{Chain: &queue.Chain{Depth: 2}}}
		g := TurnGrant(j, queue.Attempt{Rules: "v7"})
		if g.Policy.Mode != c.mode || g.Direct() != (c.mode == settings.ModeDirect) {
			t.Errorf("%s: grant policy %q, want %q", c.name, g.Policy.Mode, c.mode)
		}
		if w := queue.WallOf(j.Kind, j.Spec); w != c.wall {
			t.Errorf("%s: wall %q, want %q", c.name, w, c.wall)
		}
		if r := queue.RulesApply(j.Kind, j.Spec); r != c.rules {
			t.Errorf("%s: rules apply %v, want %v", c.name, r, c.rules)
		}
		if got := settings.MayApply(g.Policy.Mode, switchOn, false); got != c.mayApply {
			t.Errorf("%s: may apply with the switch on: %v, want %v", c.name, got, c.mayApply)
		}
		if got := settings.MayApply(g.Policy.Mode, settings.DefaultPolicy(), true); got != c.madeApply {
			t.Errorf("%s: may apply its own copy with the switch off: %v, want %v", c.name, got, c.madeApply)
		}
		if g.Owner != ids.OwnerID("own_0123456789abcdef") || g.Session != "s1" || g.Turn != "t_1" || g.Root != "s0" || g.Depth != 2 ||
			g.Rules != "v7" || g.Actions != wantActions(g.Policy.Mode) || g.Reach != nil {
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
	if queue.ModeDirect != settings.ModeDirect || queue.ModeCopy != settings.ModeCopy || queue.ModeSandbox != settings.ModeSandbox {
		t.Fatal("queue's and settings' mode names differ")
	}
	if policy.Direct != settings.ModeDirect || policy.Copy != settings.ModeCopy || policy.Sandbox != settings.ModeSandbox {
		t.Fatal("policy's and settings' mode names differ")
	}
	if policy.WallCopy != queue.WallCopy || policy.WallSandbox != queue.WallSandbox {
		t.Fatal("policy's and queue's wall names differ")
	}
}

// wantActions are a turn grant's classes by its policy: a Direct turn acts
// as the person, so it holds every class, admin and keys included.
func wantActions(mode string) run.Action {
	if mode == settings.ModeDirect {
		return run.AllActions
	}
	return run.AllActions &^ run.ActAdmin &^ run.ActKeys
}

// The wall and the grant come from the same policy, through the one
// function (policy.LimitsOf): change the job's policy and both change with
// it, the wall control stamps and routes by (queue.WallOf) and the grant's
// classes (TurnGrant).
func TestWallAndGrantChangeTogether(t *testing.T) {
	spec := queue.Spec{Folder: "/x"}
	for _, step := range []struct {
		change func(*queue.Spec)
		mode   string
	}{
		{func(*queue.Spec) {}, policy.Direct},
		{func(s *queue.Spec) { s.Isolate = true }, policy.Copy},
		{func(s *queue.Spec) { s.Mode = queue.ModeSandbox }, policy.Sandbox},
	} {
		step.change(&spec)
		j := queue.Job{Kind: queue.KindTurn, Spec: spec}
		p := PolicyOf(j)
		if p.Mode != step.mode {
			t.Fatalf("policy %q, want %q", p.Mode, step.mode)
		}
		l := policy.LimitsOf(p)
		g := TurnGrant(j, queue.Attempt{})
		if g.Actions != run.FromPolicy(p) || g.Actions.Has(run.ActAdmin) != l.Manage {
			t.Errorf("%s: grant classes %q, limits %+v", step.mode, g.Actions, l)
		}
		if w := queue.WallOf(j.Kind, j.Spec); w != l.Wall {
			t.Errorf("%s: wall %q, limits say %q", step.mode, w, l.Wall)
		}
	}
}
