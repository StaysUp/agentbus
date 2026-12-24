package gateway

import (
	"slices"
	"testing"
)

// An entry that is git and only git's options (git -C repo, git --no-pager)
// names no subcommand. It must not allow every git command, and it is
// refused when saved, since it never means what it says.
func TestGitRuleOfOnlyOptions(t *testing.T) {
	for _, rule := range []string{"git -C repo", "git -C", "git --no-pager", "git -P", "git -c core.pager=cat", "git --git-dir=.git"} {
		if RuleUnreadIn("allow", rule) == "" {
			t.Errorf("RuleUnreadIn(allow, %q) is empty: the entry is saved, but it allows nothing", rule)
		}
		// In ask or forbid it covers every git command, as written: kept.
		for _, list := range []string{"ask", "forbid"} {
			if why := RuleUnreadIn(list, rule); why != "" {
				t.Errorf("RuleUnreadIn(%s, %q) = %q, want it saved", list, rule, why)
			}
		}
		r := Rules{Allow: []string{rule}, Unlisted: Ask}
		for _, line := range []string{"git push --force origin main", "git reset --hard HEAD~5", "git -C repo push --force"} {
			if d, _ := classify(r, line); d == Allow {
				t.Errorf("allow %q lets %q run", rule, line)
			}
		}
	}
	// Entries with a subcommand still work as before.
	r := Rules{Allow: []string{"git -C repo status", "git --no-pager log"}, Unlisted: Ask}
	for _, line := range []string{"git status", "git -C other status", "git --no-pager log -5", "git log"} {
		if d, _ := classify(r, line); d != Allow {
			t.Errorf("%q is %v, want Allow", line, d)
		}
	}
	for _, rule := range []string{"git", "git -C repo status", "git --no-pager log"} {
		if why := RuleUnreadIn("allow", rule); why != "" {
			t.Errorf("RuleUnreadIn(allow, %q) = %q, want it saved", rule, why)
		}
	}
	// A forbid entry of only options still refuses every git command, as
	// before: the wide reading is the safe one there.
	f := Rules{Forbid: []string{"git --no-pager"}}
	if d, _ := classify(f, "git push"); d != Refuse {
		t.Errorf("forbid git --no-pager: git push is %v, want Refuse", d)
	}
}

// An ask entry of git and only its options holds every git command, as a
// wildcard does. An "always" on git push adds git push, which then runs,
// and the ask entry stays and still holds every other git command.
func TestAlwaysUnderGitOptionsOnlyAsk(t *testing.T) {
	ask := []string{"git --no-pager"}
	b := &guardBody{rules: Rules{Ask: ask, Unlisted: Allow}}
	if got := b.suggestRules("git push origin main"); !slices.Equal(got, []string{"git push"}) {
		t.Errorf("suggestRules = %q, want [git push]", got)
	}
	if got := b.matchedAsk("git push origin main"); len(got) != 0 {
		t.Errorf("matchedAsk = %q, want none: moving it to allow would allow nothing", got)
	}
	r := Rules{Ask: ask, Allow: []string{"git push"}, Unlisted: Allow}
	for line, want := range map[string]Decision{
		"git push origin main":         Allow,
		"git reset --hard HEAD~5":      Ask,
		"git --no-pager log":           Ask,
		"xargs git reset --hard HEAD~": Ask,
	} {
		if d, _ := classify(r, line); d != want {
			t.Errorf("%q is %v, want %v", line, d, want)
		}
	}
}
