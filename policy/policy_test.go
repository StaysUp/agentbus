package policy

import "testing"

// Direct ⊇ Copy ⊇ Sandbox: a policy is within its own and every wider one,
// never a narrower one. A policy AgentBus does not know is within nothing,
// and nothing is within it.
func TestWithinOrdersThePresets(t *testing.T) {
	order := []string{Sandbox, Copy, Direct}
	for i, p := range order {
		for j, parent := range order {
			if got, want := Of(p).Within(Of(parent)), i <= j; got != want {
				t.Errorf("%s within %s: %v, want %v", p, parent, got, want)
			}
		}
		if Of(p).Within(Of("admin")) || Of("admin").Within(Of(p)) || Of("").Within(Of(p)) {
			t.Errorf("an unknown policy and %s: one is within the other", p)
		}
	}
}

// LimitsOf gives both limits of a policy: Direct manages AgentBus, reaches
// everything and has no wall; Copy and Sandbox act on their own work in
// their wall; an unknown policy gets the tightest wall.
func TestLimitsOfThePresets(t *testing.T) {
	for _, c := range []struct {
		mode string
		want Limits
	}{
		{Direct, Limits{Manage: true}},
		{Copy, Limits{OwnOnly: true, Wall: WallCopy}},
		{Sandbox, Limits{OwnOnly: true, Wall: WallSandbox}},
		{"", Limits{OwnOnly: true, Wall: WallSandbox}},
	} {
		if got := LimitsOf(Of(c.mode)); got != c.want {
			t.Errorf("%q: %+v, want %+v", c.mode, got, c.want)
		}
	}
}
