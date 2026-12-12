package gateway

import (
	"encoding/json"
	"testing"

	"github.com/staysup/agentbus/adapter/anthropic"
)

// Forbid and Ask entries with options match other spellings of those options
// (#351): order, short clusters, long names, options after operands, and the
// usual aliases. Allow stays an exact word sequence.
func TestOptionOrder(t *testing.T) {
	r := Rules{Allow: []string{"*"}, Forbid: []string{"rm -rf", "git push --force"}, Unlisted: Ask}
	for _, l := range []string{
		"rm -rf ~",
		"rm -fr ~",
		"rm -r -f ~",
		"rm -f -r ~",
		"rm -Rf ~",
		"rm --recursive --force ~",
		"rm --force --recursive ~",
		"rm x -rf ~",
		"git push --force",
		"git push origin --force",
		"git push --force origin",
		"git push -f origin",
		"git push origin -f",
		"git push origin +main",
		"git push -4f origin main",
		"git push -6f origin",
	} {
		if d, rule := DecideCommand(r, l); d != Refuse {
			t.Errorf("%q: decided %v (rule %q); want Refuse", l, d, rule)
		}
	}
	for _, l := range []string{
		"rm -r ~",
		"rm -r build",
		"rm -f ~",
		"rm --recursive build",
		"git push origin main",
		"git push --force-with-lease origin",
		"ls -fr",
	} {
		if d, rule := DecideCommand(r, l); d != Allow {
			t.Errorf("%q: decided %v (rule %q); want Allow", l, d, rule)
		}
	}
	// An unknown word can still be the entry's options under Forbid/Ask.
	for _, l := range []string{"rm $FLAGS", `rm "$FLAGS"`, "rm ~"} {
		if d, _ := DecideCommand(r, l); d != Refuse {
			t.Errorf("%q: decided %v; want Refuse", l, d)
		}
	}

	ask := Rules{Allow: []string{"*"}, Ask: []string{"rm -rf", "git push --force"}, Unlisted: Allow}
	for _, l := range []string{"rm -fr x", "rm -r -f x", "git push -f origin", "git push origin --force", "git push origin +main", "git push -4f origin"} {
		if d, _ := DecideCommand(ask, l); d != Ask {
			t.Errorf("Ask %q: decided %v; want Ask", l, d)
		}
	}

	// Allow stays exact: alternate spellings are not allowed by the entry alone.
	allow := Rules{Allow: []string{"rm -rf", "git push --force"}, Unlisted: Refuse}
	for _, l := range []string{"rm -fr ~", "rm -r -f ~", "git push origin --force", "git push -f origin", "git push -4f origin"} {
		if d, _ := DecideCommand(allow, l); d != Refuse {
			t.Errorf("Allow exact %q: decided %v; want Refuse", l, d)
		}
	}
	for _, l := range []string{"rm -rf ~", "git push --force origin"} {
		if d, _ := DecideCommand(allow, l); d != Allow {
			t.Errorf("Allow exact %q: decided %v; want Allow", l, d)
		}
	}
	// Broadening Allow would wrongly pass these (review on #352).
	for _, tc := range []struct{ allow, line string }{
		{"git clean -n", "git clean -fdxen"},
		{"git clean -n", "git clean -fdx -e -n"},
		{"git push -n", "git push -fon origin main"},
		{"git push -n", "git push -f -o -n origin main"},
		{"rm -rf safe", `rm -fr "$TARGET"`},
	} {
		a := Rules{Allow: []string{tc.allow}, Unlisted: Ask}
		if d, _ := DecideCommand(a, tc.line); d == Allow {
			t.Errorf("Allow %q must not allow %q; got Allow", tc.allow, tc.line)
		}
	}
}

// An Ask entry that holds a known option-equivalent spelling records that
// entry on the approval. A command known only at run time records nothing.
func TestOptionAskRecordsMatchedRule(t *testing.T) {
	b := decider(t, anthropic.Adapter{}, Rules{Allow: []string{"*"}, Ask: []string{"rm -rf", "git push --force"}, Unlisted: Allow}, nil)
	for _, tc := range []struct{ line, rule string }{
		{"rm -fr x", "rm -rf"},
		{"git push -4f origin", "git push --force"},
		{"git push origin +main", "git push --force"},
	} {
		b.asked = nil
		b.decide("0", "t1", "Bash", json.RawMessage(`{}`), bashItem(tc.line))
		if got := rulesHeld(b); len(got) != 1 || got[0] != tc.rule {
			t.Errorf("%q held rules %v; want [%q]", tc.line, got, tc.rule)
		}
	}
	for _, line := range []string{"rm *", "rm $FLAGS x", `rm "$FLAGS" x`, "rm ~", "git $SUB origin", "git push $X"} {
		b.asked = nil
		b.decide("0", "t1", "Bash", json.RawMessage(`{}`), bashItem(line))
		if got := rulesHeld(b); len(got) != 0 {
			t.Errorf("run-time %q held rules %v; want none", line, got)
		}
	}
}
