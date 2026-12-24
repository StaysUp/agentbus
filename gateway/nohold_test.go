package gateway

import "testing"

// A Copy or Direct turn waits for no one (settings.NoRules). From 0.7.2 its
// commands are read, for the forbid list, and a command whose name is known
// only at run time was held for 60 s and then refused, with no rule asking
// (seen 2026-12-24: "$M/agentbus version" in a Direct turn under the default
// rules).
func TestNoHoldRunsWhatIsNotRead(t *testing.T) {
	lines := []string{
		"$M/agentbus version",
		`M=$(mktemp -d /tmp/x.XXXXXX); tar xzf a.tgz -C $M; $M/agentbus version | head -1`,
		"for f in ./a ./b; do $f; done",
		"env $OPTS ls",
		"timeout --frobnicate 60 ls",
	}
	none := Rules{Allow: []string{"*", "tool:*"}, NoHold: true}
	if none.guards() {
		t.Error("a turn with no forbid entry is guarded; there is nothing to refuse or hold")
	}
	some := none
	some.Forbid = []string{"shutdown now"}
	for _, line := range lines {
		if d, rule := DecideCommand(none, line); d != Allow {
			t.Errorf("no forbid: %q decided %d by %q, want it to run", line, d, rule)
		}
		if d, rule := DecideCommand(some, line); d == Ask {
			t.Errorf("a forbid list: %q is held (by %q), want it run or refused", line, rule)
		}
		held := none
		held.NoHold, held.Unlisted = false, Ask
		if d, _ := DecideCommand(held, line); d != Ask {
			t.Errorf("a Sandbox turn: %q decided %d, want it held", line, d)
		}
	}
}

// A forbid still refuses what it could be, read or not.
func TestNoHoldKeepsForbid(t *testing.T) {
	r := Rules{Allow: []string{"*", "tool:*"}, Forbid: []string{"git push"}, NoHold: true}
	for _, line := range []string{"git push", "$GIT push", `bash -c "$S"`, `eval "$S"`, "sudo --frobnicate git push"} {
		if d, _ := DecideCommand(r, line); d != Refuse {
			t.Errorf("%q decided %d, want it refused", line, d)
		}
	}
	if d, _ := DecideCommand(r, "$M/agentbus version"); d == Ask {
		t.Error("held in a turn where nothing waits")
	}
}
