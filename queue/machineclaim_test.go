package queue

import (
	"errors"
	"testing"

	"github.com/staysup/agentbus/policy"
)

// A sign-in that named no machine, as one let in before 0.8.1 may have, claims by its
// report no removed machine of another key's: it would take its sessions.
func TestAReportClaimsNoOtherKeysRemovedMachine(t *testing.T) {
	t.Parallel()
	q, _ := open(t)
	root := madeKey(t, q, "root", "", policy.Root()).ID
	alice, bob := madeKey(t, q, "alice", root, policy.Spec{}).ID, madeKey(t, q, "bob", root, policy.Spec{}).ID
	const machine = "con_00000000000000e1"
	nameless := func(key, tok string) Runner {
		t.Helper()
		rn, err := q.RegisterRunner(DefaultTeam, tok, nil, HashToken(tok), nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := q.db.Exec(`UPDATE runners SET key = ? WHERE id = ?`, key, rn.ID); err != nil {
			t.Fatal(err)
		}
		return rn
	}
	if named, err := q.NameMachine(nameless(bob, "b1").ID, machine); err != nil || !named {
		t.Fatalf("a new machine: %t %v", named, err)
	}
	if _, err := q.db.Exec(`UPDATE runners SET removed = 1`); err != nil {
		t.Fatal(err)
	}
	if named, err := q.NameMachine(nameless(alice, "a1").ID, machine); named || !errors.Is(err, ErrMachineHeld) {
		t.Errorf("alice's claims bob's removed machine: %t %v", named, err)
	}
	if named, err := q.NameMachine(nameless(bob, "b2").ID, machine); err != nil || !named {
		t.Errorf("bob's own: %t %v", named, err)
	}
}
