package policy

import (
	"strings"
	"testing"
)

// Direct ⊇ Copy: a policy is within its own and every wider one,
// never a narrower one. A policy AgentBus does not know is within nothing,
// and nothing is within it.
func TestWithinOrdersThePresets(t *testing.T) {
	order := []string{Copy, Direct}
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

// Losing adds what a spec does not forbid yet, and nothing twice.
func TestLosing(t *testing.T) {
	for _, c := range []struct {
		name  string
		had   []Rule
		want  string
		added bool
	}{
		{"nothing yet", nil, "permissions, applyWorkspace", true},
		{"one of them", []Rule{{Action: "applyWorkspace"}}, "applyWorkspace, permissions", true},
		{"both", CopyLines(), "permissions, applyWorkspace", false},
		{"a wider one", []Rule{{Action: "write"}, {Action: "permissions"}}, "write, permissions", false},
		{"one that skips a session", []Rule{{Action: "applyWorkspace", Except: []string{"Session::s"}}, {Action: "permissions"}},
			"applyWorkspace except Session::s, permissions, applyWorkspace", true},
	} {
		out, added := Spec{Forbid: c.had}.Losing(CopyLines())
		var got []string
		for _, r := range out.Forbid {
			got = append(got, r.String())
		}
		if s := strings.Join(got, ", "); s != c.want || added != c.added {
			t.Errorf("%s: %s, added %v; want %s, %v", c.name, s, added, c.want, c.added)
		}
	}
}

// Sandbox, stored by a release before 0.7.4, reads as Copy: an agent or a job
// that names it works in a copy. No other word changes.
func TestStoredSandboxIsCopy(t *testing.T) {
	if Of("sandbox") != Of(Copy) {
		t.Errorf("sandbox is %+v, want %+v", Of("sandbox"), Of(Copy))
	}
	for _, m := range []string{Direct, Copy, "", "Sandbox", "admin"} {
		if StoredMode(m) != m {
			t.Errorf("%q reads as %q", m, StoredMode(m))
		}
	}
}
