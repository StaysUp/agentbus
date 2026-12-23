package run

import (
	"testing"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/settings"
)

// A forbid of edits holds in every mode, or the turn does not start (review
// 2 P2 4): a harness whose own flags cannot keep edits off where the turn
// runs is refused by the one check the engine asks (harness.Refusal), which
// reads the harness's declared EditsOff. OpenCode's Copy turn allowed every
// action, edits too, under a forbid of tool:edit.
func TestEditForbidHoldsOrRefusesInEveryMode(t *testing.T) {
	p := settings.Policy{Allow: []string{"*", "tool:*"}, Ask: []string{}, Forbid: []string{"tool:edit"}}
	noRules, _ := settings.NoRules(p)
	modes := map[string]struct {
		perm settings.Policy
		set  func(*harness.Turn)
	}{
		"direct":  {noRules, func(*harness.Turn) {}},
		"copy":    {noRules, func(t *harness.Turn) { t.InWall, t.NoChecks = true, true }},
		"sandbox": {p, func(t *harness.Turn) { t.InWall = true }},
	}
	// Whether each harness's turn is refused, by mode. Claude Code's deny
	// wins under bypassPermissions; codex keeps edits off only with its own
	// sandbox, which cannot start in the wall; OpenCode and Antigravity
	// keep them off only with their checks on.
	refused := map[string]map[string]bool{
		"claude":   {},
		"codex":    {"copy": true, "sandbox": true},
		"agy":      {"copy": true},
		"opencode": {"copy": true},
		"shell":    {},
	}
	folder := t.TempDir()
	for _, h := range harness.All() {
		name := h.Info().Name
		want, ok := refused[name]
		if !ok {
			t.Errorf("%s: no case here; add one", name)
			continue
		}
		for mode, m := range modes {
			w, _ := writesFor(h, folder, m.perm, nil)
			if len(w.Edit) != 0 {
				t.Fatalf("%s %s: a forbid of tool:edit gave edits %v", name, mode, w.Edit)
			}
			spec := turnSpec("", "", "", w, m.perm, "hi")
			m.set(&spec)
			if got := harness.Refusal(h, spec) != ""; got != want[mode] {
				t.Errorf("%s %s with tool:edit forbidden: refused %v, want %v", name, mode, got, want[mode])
			}
		}
	}
}
