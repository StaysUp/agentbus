package harness

import (
	"slices"
	"testing"
)

// Only agy names the links a session's home got up to 0.7.8, which an
// agent's home loses (HomeLinks).
func TestOnlyAgyNamesHomeLinks(t *testing.T) {
	for _, h := range All() {
		i := h.Info()
		if want := map[string][]string{"agy": {".gemini/antigravity-cli/antigravity-oauth-token", ".gemini/antigravity-unified-session"}}[i.Name]; !slices.Equal(i.HomeLinks, want) {
			t.Errorf("%s links %v", i.Name, i.HomeLinks)
		}
	}
}
