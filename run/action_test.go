package run

import (
	"math/bits"
	"testing"

	"github.com/staysup/agentbus/policy"
)

// The class vocabulary is pinned here: nine distinct bits in a uint16, mail
// the ninth. ActMail = 1<<8 does not fit a uint8, so compiling
// at all proves the widening; these tests pin the values, the names and the
// derivations so a new class cannot slip past review.
func TestActionClasses(t *testing.T) {
	classes := []struct {
		a    Action
		name string
	}{
		{ActRead, "read"},
		{ActRun, "run"},
		{ActApply, "apply"},
		{ActSessionCreate, "session.create"},
		{ActWorkspaceCreate, "workspace.create"},
		{ActAdmin, "admin"},
		{ActCopy, "copy"},
		{ActKeys, "keys"},
		{ActMail, "mail"},
	}
	for i, c := range classes {
		if want := Action(1 << uint(i)); c.a != want {
			t.Errorf("%s = %d, want %d", c.name, c.a, want)
		}
		if got := c.a.String(); got != c.name {
			t.Errorf("the class %d names %q, want %q", i, got, c.name)
		}
	}
	if want := "read run apply session.create workspace.create admin copy keys mail"; AllActions.String() != want {
		t.Errorf("AllActions names %q, want %q", AllActions.String(), want)
	}
	if n := bits.OnesCount(uint(AllActions)); n != len(classes) {
		t.Errorf("AllActions holds %d classes, want %d", n, len(classes))
	}
	if Action(0).String() != "" {
		t.Errorf("the empty class names %q", Action(0).String())
	}
}

// Turn tokens and the policies under them hold mail: every policy that does
// not manage AgentBus holds turnActions, which includes ActMail and still
// excludes admin and keys; Direct holds everything; an unknown policy holds
// nothing.
func TestFromPolicyIncludesMail(t *testing.T) {
	if !FromPolicy(policy.Of(policy.Direct)).Has(ActMail) {
		t.Error("a Direct grant holds no mail")
	}
	for _, m := range []string{policy.Copy, policy.Sandbox} {
		a := FromPolicy(policy.Of(m))
		if !a.Has(ActMail) {
			t.Errorf("a %s grant holds no mail", m)
		}
		if a.Has(ActAdmin) || a.Has(ActKeys) {
			t.Errorf("a %s grant holds admin or keys", m)
		}
	}
	if !turnActions.Has(ActMail) || turnActions.Has(ActAdmin) || turnActions.Has(ActKeys) {
		t.Error("turnActions is not every class but admin and keys")
	}
	if a := FromPolicy(policy.Of("nonsense")); a != 0 {
		t.Errorf("an unknown policy holds %v", a)
	}
}

// Verify a participant-shaped grant holds only ActMail with NowhereReach:
// Nowhere checks pass for ActMail, all other actions and session/workspace
// checks are denied, and a nil Reach fails closed.
func TestMailOnlyGrant(t *testing.T) {
	g := Grant{Actions: ActMail, Reach: NowhereReach}
	if ok, err := g.May(ActMail, Nowhere); !ok || err != nil {
		t.Errorf("a mail grant at Nowhere: %v %v", ok, err)
	}
	if ok, _ := g.May(ActRun, Nowhere); ok {
		t.Error("a mail grant holds run")
	}
	if ok, _ := g.May(ActMail, InSession("s_a")); ok {
		t.Error("a mail grant's nowhere reach holds a session")
	}
	g.Reach = nil
	if ok, _ := g.May(ActMail, Nowhere); ok {
		t.Error("a nil reach refuses even Nowhere")
	}
}
