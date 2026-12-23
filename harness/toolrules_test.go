package harness

import (
	"slices"
	"strings"
	"testing"
)

// tool:edit off denies exactly the tools Claude Code's ToolRules name: one
// list (claudeEditTools) feeds both the deny and the save check's hint
// (#386), so the two cannot drift.
func TestClaudeEditDenyIsItsToolRule(t *testing.T) {
	var own []string
	for _, tr := range (claude{}).Info().ToolRules {
		if tr.Name == "edit" {
			own = tr.Own
		}
	}
	if len(own) == 0 {
		t.Fatal("claude lists no tool rule edit")
	}
	a := claude{}.Args(Turn{Prompt: "p"})
	i := slices.Index(a, "--disallowedTools")
	if i < 0 {
		t.Fatal("no --disallowedTools")
	}
	denied := strings.Split(a[i+1], ",")
	for _, name := range own {
		if !slices.Contains(denied, name) {
			t.Errorf("tool:edit off: %s is not denied (%v)", name, denied)
		}
	}
}

// Every runnable harness that runs an agent lists tool:edit, which
// run.writesFor decides for all of them, and none says it can hold an edit
// for a person: an ask on tool:edit is refused at save (#387).
func TestEveryAgentFollowsEdit(t *testing.T) {
	for _, h := range All() {
		info := h.Info()
		if info.NoModel {
			if len(info.ToolRules) != 0 {
				t.Errorf("%s runs no agent but lists tool rules", info.Name)
			}
			continue
		}
		i := slices.IndexFunc(info.ToolRules, func(tr ToolRule) bool { return tr.Name == "edit" })
		if i < 0 {
			t.Errorf("%s lists no tool rule edit", info.Name)
			continue
		}
		if info.ToolRules[i].Hold {
			t.Errorf("%s says it holds an edit for a person; no Args of it does", info.Name)
		}
	}
}
