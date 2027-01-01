package policy

import (
	"strings"
	"testing"
)

// A machine is its own key's, and that of each key above. To a line it has no name: one that names
// it shares nothing and narrows nothing, as its warning says, and one with no on holds.
func TestAMachineIsItsKeysAndNoLineNamesIt(t *testing.T) {
	t.Parallel()
	const on = "Machine::con_00000000000000aa"
	root := Root()
	made := &Made{Of: []string{"key_bob", "key_root"}}
	ask := Ask{Action: "removeRunner", On: on, Made: made}
	chain := func(key string, s Spec) []Link { return []Link{{"key_root", &root}, {key, &s}} }
	named := Rule{Action: "permissions", On: on}
	for name, c := range map[string]struct {
		chain []Link
		want  bool
	}{
		"its own key":                 {chain("key_bob", Spec{}), true},
		"the root":                    {chain("key_x", Spec{})[:1], true},
		"another key":                 {chain("key_alice", Spec{}), false},
		"forbidden with no on":        {chain("key_bob", Spec{Forbid: []Rule{{Action: "permissions"}}}), false},
		"a forbid that names it":      {chain("key_bob", Spec{Forbid: []Rule{named}}), true},
		"an allow that names it only": {chain("key_bob", Spec{Allow: []Rule{named}}), false},
	} {
		if d := Decide(c.chain, ask); d.Allow != c.want {
			t.Errorf("%s: %+v, want %t", name, d, c.want)
		}
	}
	if w := strings.Join((&Spec{Allow: []Rule{named}}).Warnings(nil), ""); !strings.Contains(w, "it matches nothing") {
		t.Errorf("a line that names a machine: %q", w)
	}
	if Losing(Spec{}, Spec{Allow: []Rule{named}}) != "" {
		t.Error("a line that names a machine is said to share it")
	}
}
