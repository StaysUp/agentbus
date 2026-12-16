package gateway

import "testing"

// An entry that is git and only git's options (git -C repo, git --no-pager)
// names no subcommand. It must not allow every git command, and it is
// refused when saved, since it never means what it says.
func TestGitRuleOfOnlyOptions(t *testing.T) {
	for _, rule := range []string{"git -C repo", "git -C", "git --no-pager", "git -P", "git -c core.pager=cat", "git --git-dir=.git"} {
		if RuleUnread(rule) == "" {
			t.Errorf("RuleUnread(%q) is empty: the entry is saved, but it names no git subcommand", rule)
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
		if why := RuleUnread(rule); why != "" {
			t.Errorf("RuleUnread(%q) = %q, want it saved", rule, why)
		}
	}
	// A forbid entry of only options still refuses every git command, as
	// before: the wide reading is the safe one there.
	f := Rules{Forbid: []string{"git --no-pager"}}
	if d, _ := classify(f, "git push"); d != Refuse {
		t.Errorf("forbid git --no-pager: git push is %v, want Refuse", d)
	}
}
