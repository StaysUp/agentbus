package harness

import (
	"slices"
	"testing"
)

// Expected finds each harness's listed folders as State does: a variable's
// absolute value, else Default below HOME, and an absolute Default as it
// is, in each environment given, each once.
func TestExpectedFindsEachFolder(t *testing.T) {
	turn := []string{"HOME=/session/home"}
	host := []string{"HOME=/Users/me", "CODEX_HOME=/elsewhere/codex"}
	got := Expected(turn, host, host)
	has := func(root, rel string) bool {
		return slices.ContainsFunc(got, func(p ExpectedPath) bool { return p.Root == root && p.Rel == rel && p.Why != "" })
	}
	for _, w := range [][2]string{
		{"/session/home", ".claude/plugins"},
		{"/Users/me", ".claude/plugins"},
		{"/Users/me", ".claude.json.*"},
		{"/private/tmp", "cc-socks-*"},
		{"/elsewhere/codex", "sessions"},
		{"/session/home", ".codex/sessions"},
		{"/Users/me", ".local/bin/.update_test*"},
	} {
		if !has(w[0], w[1]) {
			t.Errorf("no expected %s below %s in %v", w[1], w[0], got)
		}
	}
	if has("/Users/me", ".codex/sessions") {
		t.Error("CODEX_HOME is set, yet ~/.codex is listed for it")
	}
	seen := map[ExpectedPath]bool{}
	for _, p := range got {
		if seen[p] {
			t.Errorf("%v listed twice", p)
		}
		seen[p] = true
	}
}

// Match takes the path itself and what is below it, a "*" in a part by
// filepath.Match, and nothing beside it.
func TestExpectedMatch(t *testing.T) {
	plugins := ExpectedPath{Root: "/Users/me", Rel: ".claude/plugins"}
	config := ExpectedPath{Root: "/Users/me", Rel: ".claude.json.*"}
	codex := ExpectedPath{Root: "/Users/me", Rel: ".codex/state_*"}
	for _, c := range []struct {
		p    ExpectedPath
		path string
		want bool
	}{
		{plugins, "/Users/me/.claude/plugins", true},
		{plugins, "/Users/me/.claude/plugins/cache/x/.in_use/1", true},
		{plugins, "/Users/me/.claude/pluginsx", false},
		{plugins, "/Users/me/.claude", false},
		{plugins, "/Users/mex/.claude/plugins", false},
		{config, "/Users/me/.claude.json.lock", true},
		{config, "/Users/me/.claude.json.tmp.4182.1765432109876", true},
		{config, "/Users/me/.claude.json", false},
		{codex, "/Users/me/.codex/state_5.sqlite-wal", true},
		{codex, "/Users/me/.codex/logs_5.sqlite", false},
	} {
		if got := c.p.Match(c.p.Root, c.path); got != c.want {
			t.Errorf("%v.Match(%q) = %v, want %v", c.p, c.path, got, c.want)
		}
	}
}

// No expected path is one a harness's State lets a turn write: a write
// the wall allows is never refused, so such an entry would only mislead.
func TestExpectedIsNotState(t *testing.T) {
	env := []string{"HOME=/Users/me"}
	for _, s := range State(env) {
		for _, x := range Expected(env) {
			if x.Root == s.Root && x.Match(x.Root, s.Root+"/"+s.Rel) {
				t.Errorf("%s/%s is both state and expected (%s)", s.Root, s.Rel, x.Rel)
			}
		}
	}
}
