package harness

import (
	"slices"
	"strings"
	"testing"
)

// tool:read off (Turn.NoRead) denies Claude Code's tools that read files,
// and only then; a harness with no such tool refuses the turn instead of
// running it with reading on.
func TestReadOff(t *testing.T) {
	denied := func(noRead bool) []string {
		a := claude{}.Args(Turn{NoRead: noRead, Prompt: "p"})
		i := slices.Index(a, "--disallowedTools")
		if i < 0 {
			return nil
		}
		return strings.Split(a[i+1], ",")
	}
	for _, name := range []string{"Read", "Grep", "Glob"} {
		if !slices.Contains(denied(true), name) {
			t.Errorf("claude, tool:read off: %s is not denied", name)
		}
		if slices.Contains(denied(false), name) {
			t.Errorf("claude, tool:read on: %s is denied", name)
		}
	}
	if why := (claude{}).Refuse(Turn{NoRead: true}); why != "" {
		t.Errorf("claude refuses a turn with tool:read off: %q", why)
	}
	for _, name := range []string{"codex", "opencode", "agy"} {
		h, ok := Get(name)
		if !ok {
			t.Fatalf("no harness %s", name)
		}
		if h.Refuse(Turn{NoRead: true}) == "" {
			t.Errorf("%s runs a turn with tool:read off", name)
		}
		if why := h.Refuse(Turn{InWall: true, Writes: Writes{Edit: []string{"/w"}}}); why != "" {
			t.Errorf("%s refuses a turn with tool:read on: %q", name, why)
		}
	}
}
