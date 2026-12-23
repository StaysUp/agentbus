package policy

import (
	"strings"
	"testing"
)

// Each action is filed under one level: a level's word under itself, a
// tool's call under the level it names, an op under the vocabulary's.
func TestActionLevel(t *testing.T) {
	t.Parallel()
	for action, want := range map[string]Level{"read": Read, "permissions": Permissions, "tool:send": Send, "tool:read": Read,
		"startTurn": Write, "listSecrets": Permissions, "discardWorkspace": Delete, "runShell": Permissions} {
		if l, ok := ActionLevel(action); !ok || l != want {
			t.Errorf("%s: %s %v, want %s", action, l, ok, want)
		}
	}
	for _, action := range []string{"", "admin", "tool:permissions", "tool:", "tool:startTurn", "StartTurn"} {
		if l, ok := ActionLevel(action); ok {
			t.Errorf("%q is filed under %s", action, l)
		}
	}
}

// Rules already made, such as a decoded request's, pass the same check.
func TestSpecCheck(t *testing.T) {
	t.Parallel()
	good := Spec{Allow: []Rule{{Action: "read"}, {Action: "tool:send", On: "Tool::github_*"}},
		Forbid: []Rule{{Action: "permissions", Except: []string{"createAgent"}}}, Budget: &Budget{LimitUSD: 0.01, Per: PerMonth}}
	if r := good.Check(nil); r != nil {
		t.Fatal(r)
	}
	for _, c := range []struct {
		s     Spec
		field string
	}{
		{Spec{Allow: []Rule{{Action: "read"}, {Action: "own"}}}, "allow[1].action"},
		{Spec{Forbid: []Rule{{Action: "read", On: "Robot::x"}}}, "forbid[0].on"},
		{Spec{Forbid: []Rule{{Action: "write", Except: []string{"createKey"}}}}, "forbid[0].except[0]"},
		{Spec{Budget: &Budget{LimitUSD: 5, Per: "day"}}, "budget.per"},
	} {
		if r := c.s.Check(nil); r == nil || r.Field != c.field || !strings.HasPrefix(r.Error(), c.field+": ") {
			t.Errorf("%+v: %v, want %s", c.s, r, c.field)
		}
	}
}
