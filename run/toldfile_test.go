package run

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/harness"
)

// What a turn is told goes above the agent's own text for the same file, and on a
// Mac a path in other letters is that file.
func TestToldFile(t *testing.T) {
	for _, c := range []struct{ memory, want map[string]string }{
		{nil, map[string]string{"AGENTS.md": "told"}},
		{map[string]string{"AGENTS.md": "own", "n.md": "n"}, map[string]string{"AGENTS.md": "told\n\nown", "n.md": "n"}},
		{map[string]string{"agents.md": "own"}, map[string]string{"AGENTS.md": "told\n\nown"}},
	} {
		was := maps.Clone(c.memory)
		if got := toldFile(c.memory, "AGENTS.md", "told"); !maps.Equal(got, c.want) || !maps.Equal(c.memory, was) {
			t.Errorf("%v: %v, want %v", was, got, c.want)
		}
	}
}

// The rules come from the top down, each under its key's id, then the role. Over
// 64 KiB the turn does not start, and no text is cut.
func TestToldText(t *testing.T) {
	rules := []Rules{{"key_a", "first\n"}, {"key_e", " "}, {"key_b", "second"}}
	want := "Rules from the key key_a, which is above yours:\n\nfirst\n\nRules from the key key_b, which is above yours:\n\nsecond\n\n" +
		`You are the AgentBus agent "B". What you are for: role`
	if got := toldText(rules, "B", "role"); got != want {
		t.Errorf("told %q, want %q", got, want)
	}
	room := MaxTold - len(toldText([]Rules{{"key_a", "x"}}, "B", "role")) + 1
	if why := ToldTooMuch([]Rules{{"key_a", strings.Repeat("x", room)}}, "B", "role"); why != "" {
		t.Errorf("64 KiB: %s", why)
	}
	if why := ToldTooMuch([]Rules{{"key_a", strings.Repeat("x", room+1)}}, "B", "role"); !strings.Contains(why, "65537") || !strings.Contains(why, "65536") {
		t.Errorf("a byte more: %q", why)
	}
}

// Antigravity takes 24,000 bytes of one file and about 60,000 of all it reads, and
// leaves the rest out unsaid (agy 1.6.4, 2027-01-01): a turn over either does not
// start. OpenCode takes any size.
func TestReadsLess(t *testing.T) {
	agy, _ := harness.Get("agy")
	opencode, _ := harness.Get("opencode")
	home, folder := t.TempDir(), t.TempDir()
	put := func(dir, name string, n int) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(strings.Repeat("x", n)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(h harness.Harness, step, want string) {
		t.Helper()
		if why := readsLess(h.Info(), home, folder); (why == "") != (want == "") || !strings.Contains(why, want) {
			t.Errorf("%s: %q, want %q in it", step, why, want)
		}
	}
	put(home, ".gemini/GEMINI.md", 24000)
	check(agy, "24,000 bytes", "")
	put(home, ".gemini/GEMINI.md", 24001)
	check(agy, "a byte more", "at most 24000 bytes")
	put(home, ".gemini/GEMINI.md", 12000)
	put(folder, "AGENTS.md", 90000)
	check(agy, "a large file in the folder, cut there", "")
	put(folder, "GEMINI.md", 23001)
	check(agy, "two in the folder", "at most 59000 bytes")
	put(folder, "GEMINI.md", 23000)
	check(agy, "one byte fewer", "")
	put(home, ".gemini/config/AGENTS.md", 1)
	check(agy, "one more in the home", "at most 59000 bytes")
	put(home, filepath.Join(opencode.Info().ConfigDir, "AGENTS.md"), 200000)
	check(opencode, "opencode", "")
}
