package run

import (
	"slices"
	"testing"

	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/harness"
)

func TestTurnRules(t *testing.T) {
	e := &Engine{}
	// t_1: forbid git push, allow ls, allow git fetch once.
	e.turnRules.set("s1", "t_1", []string{"ls"}, nil, []string{"git push"}, []string{"git fetch origin"}, false)
	// t_2: every list empty, the ask default for a command on no list.
	e.turnRules.set("s1", "t_2", nil, nil, nil, nil, false)
	if got := e.Forbid("s1", "t_1"); !slices.Equal(got, []string{"git push"}) {
		t.Errorf("Forbid = %q", got)
	}
	if got := e.Allow("s1", "t_1"); !slices.Equal(got, []string{"ls"}) {
		t.Errorf("Allow = %q", got)
	}
	if got := e.AllowOnce("s1", "t_1"); !slices.Equal(got, []string{"git fetch origin"}) {
		t.Errorf("AllowOnce = %q", got)
	}
	// A live turn holds a command on no list for a person.
	if got := e.Unlisted("s1", "t_1"); got != gateway.Ask {
		t.Errorf("Unlisted t_1 = %v, want Ask", got)
	}
	if got := e.Unlisted("s1", "t_2"); got != gateway.Ask {
		t.Errorf("Unlisted t_2 = %v, want Ask", got)
	}
	if got := e.Forbid("s1", "t_2"); got != nil {
		t.Errorf("a turn without forbid got %q", got)
	}
	// A turn that is not live is not guarded: a command on no list runs.
	if got := e.Unlisted("s1", "gone"); got != gateway.Allow {
		t.Errorf("Unlisted of an unknown turn = %v, want Allow", got)
	}
	e.turnRules.clear("s1", "t_1")
	if got := e.Forbid("s1", "t_1"); got != nil {
		t.Errorf("after clear: %q", got)
	}
	if got := e.Unlisted("s1", "t_1"); got != gateway.Allow {
		t.Errorf("after clear, Unlisted = %v, want Allow", got)
	}
}

// A turn with the tool server gets its harness's replacements for the gateway,
// guarded or not: a Copy turn (no rules) is still not guarded for commands,
// and a Sandbox turn keeps its rules beside them. clear forgets both.
func TestTurnReplacements(t *testing.T) {
	e := &Engine{}
	rs := []harness.Replacement{{Tool: "Bash", Field: "run_in_background", Value: "true", By: "run_command", Why: "w"}}
	e.turnRules.replace("s1", "copy", rs)
	if got := e.Replaced("s1", "copy"); !slices.Equal(got, rs) {
		t.Errorf("Replaced = %+v", got)
	}
	if got := e.Unlisted("s1", "copy"); got != gateway.Allow {
		t.Errorf("a Copy turn with replacements: Unlisted = %v, want Allow", got)
	}
	e.turnRules.set("s1", "sandbox", nil, nil, []string{"git push"}, nil, false)
	e.turnRules.replace("s1", "sandbox", rs)
	if got := e.Forbid("s1", "sandbox"); !slices.Equal(got, []string{"git push"}) || e.Unlisted("s1", "sandbox") != gateway.Ask {
		t.Errorf("a Sandbox turn lost its rules: forbid %q", got)
	}
	if got := e.Replaced("s1", "sandbox"); !slices.Equal(got, rs) {
		t.Errorf("Replaced = %+v", got)
	}
	e.turnRules.replace("s1", "none", nil)
	if got := e.Replaced("s1", "none"); got != nil {
		t.Errorf("no replacements: %+v", got)
	}
	e.turnRules.clear("s1", "copy")
	if got := e.Replaced("s1", "copy"); got != nil {
		t.Errorf("after clear: %+v", got)
	}
}

// set and replace keep each other's part of a turn, whichever comes first.
func TestTurnReplacementsEitherOrder(t *testing.T) {
	e := &Engine{}
	rs := []harness.Replacement{{Tool: "Monitor", By: "run_command", Why: "w"}}
	e.turnRules.replace("s1", "t_1", rs)
	e.turnRules.set("s1", "t_1", nil, nil, []string{"git push"}, nil, false)
	if got := e.Replaced("s1", "t_1"); !slices.Equal(got, rs) {
		t.Errorf("set after replace lost the replacements: %+v", got)
	}
	if got := e.Forbid("s1", "t_1"); !slices.Equal(got, []string{"git push"}) {
		t.Errorf("Forbid = %q", got)
	}
}

// A Copy or Direct turn waits for no one: its forbid list refuses, and what is
// on no list runs. A Sandbox turn holds it.
func TestNoHoldTurnRunsTheUnlisted(t *testing.T) {
	e := &Engine{}
	e.turnRules.set("s1", "direct", []string{"*", "tool:*"}, nil, []string{"git push"}, nil, true)
	e.turnRules.set("s1", "sandbox", []string{"*", "tool:*"}, nil, []string{"git push"}, nil, false)
	if got := e.Unlisted("s1", "direct"); got != gateway.Allow {
		t.Errorf("Unlisted of a Direct turn = %v, want Allow", got)
	}
	if got := e.Unlisted("s1", "sandbox"); got != gateway.Ask {
		t.Errorf("Unlisted of a Sandbox turn = %v, want Ask", got)
	}
	if got := e.Forbid("s1", "direct"); len(got) != 1 {
		t.Errorf("Forbid of a Direct turn = %v, want its one entry", got)
	}
}
