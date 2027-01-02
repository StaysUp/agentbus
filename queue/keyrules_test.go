package queue

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/policy"
)

func rulesChange(text string) KeyChange { return KeyChange{Rules: &text} }

// A key's rules are for the keys below it, the root's first and never its own. The
// key itself or one above it changes them, never one below, and never from a
// version that is not in force. A change of the rules keeps the policy, and the
// reverse, and each is due as a key.updated.
func TestRulesAreForTheKeysBelow(t *testing.T) {
	q, _ := open(t)
	root := testRoot(t, q)
	mid := madeKey(t, q, "mid", root.ID, policy.Spec{Forbid: lines("delete")})
	between := madeKey(t, q, "between", mid.ID, policy.Spec{})
	low := madeKey(t, q, "low", between.ID, policy.Spec{})
	beside := madeKey(t, q, "beside", root.ID, policy.Spec{})
	change := func(id, by string, version int, c KeyChange) (Key, error) {
		return q.UpdateKey(DefaultTeam, id, byRef(by), version, c, nil, time.Unix(1_800_000_100, 0))
	}
	above := func(id string, want ...KeyRules) {
		t.Helper()
		if got, err := q.RulesAbove(DefaultTeam, id); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("above %s: %v %v, want %v", id, got, err, want)
		}
	}
	above(low.ID)
	for _, c := range []struct {
		id, by, text string
		version      int
	}{{mid.ID, root.ID, "mid's", 1}, {root.ID, root.ID, "root's", root.Version}, {low.ID, mid.ID, "low's", 1}} {
		k, err := change(c.id, c.by, c.version, rulesChange(c.text))
		if err != nil || k.Rules != c.text || k.Version != c.version+1 {
			t.Fatalf("rules of %s: %+v %v", c.id, k, err)
		}
	}
	r, m, l := KeyRules{root.ID, "root's"}, KeyRules{mid.ID, "mid's"}, KeyRules{low.ID, "low's"}
	above(root.ID)
	above(mid.ID, r)
	above(beside.ID, r)
	above(between.ID, r, m)
	above(low.ID, r, m)
	above(madeKey(t, q, "under", low.ID, policy.Spec{}).ID, r, m, l)

	// A key changes no rules it is under.
	for _, by := range []string{low.ID, between.ID, beside.ID} {
		if _, err := change(mid.ID, by, 2, rulesChange("")); !errors.Is(err, ErrNotAbove) {
			t.Errorf("mid's rules, by %s: %v", by, err)
		}
	}
	if _, err := change(root.ID, mid.ID, root.Version+1, rulesChange("")); !errors.Is(err, ErrRootKey) {
		t.Errorf("the root's rules, by mid: %v", err)
	}
	var stale *KeyVersionError
	if _, err := change(mid.ID, root.ID, 1, rulesChange("older")); !errors.As(err, &stale) || stale.Version != 2 {
		t.Errorf("a stale version: %v", err)
	}
	for name, text := range map[string]string{"too long": strings.Repeat("x", MaxRules+1), "a NUL": "x\x00", "no text": "\xff"} {
		if _, err := change(mid.ID, root.ID, 2, rulesChange(text)); !errors.Is(err, ErrRulesText) {
			t.Errorf("%s: %v", name, err)
		}
	}
	above(low.ID, r, m)

	// The policy and the rules, each kept by a change of the other.
	if k, err := q.Key(DefaultTeam, mid.ID); err != nil || k.Rules != "mid's" || len(k.Policy.Forbid) != 1 {
		t.Errorf("mid after its rules: %+v %v", k, err)
	}
	setLines(t, q, mid.ID, 2, policy.Spec{Forbid: lines("delete", "send")})
	above(low.ID, r, m)
	if _, err := change(mid.ID, mid.ID, 3, rulesChange("")); err != nil {
		t.Errorf("mid takes out its own: %v", err)
	}
	above(low.ID, r)
	var due []string
	if _, err := q.SettleDue(100, func(d Due) error {
		if d.APIKey.ID == mid.ID {
			due = append(due, d.What+" "+d.APIKey.Rules+" "+strings.Repeat("f", len(d.APIKey.Policy.Forbid)))
		}
		return nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	if want := []string{"key.made  f", "key.updated mid's f", "key.updated mid's ff", "key.updated  ff"}; !reflect.DeepEqual(due, want) {
		t.Errorf("due %q, want %q", due, want)
	}
}
