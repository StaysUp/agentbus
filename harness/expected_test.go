package harness

import (
	"slices"
	"strings"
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
// Nor does a State pattern match a name of an expected path: a turn may
// rename a name a pattern matches, so a folder of that name a harness
// reads outside the wall could be put aside and replaced. Codex's State
// .tmp* matched .tmp, the staging folder of its plugins (reported
// privately 2026-12-14), and now .tmp* is expected.
func TestExpectedIsNotState(t *testing.T) {
	for _, env := range [][]string{{"HOME=/Users/me"}, {"HOME=/Users/me", "CODEX_HOME=/c", "CLAUDE_CONFIG_DIR=/cc"}} {
		for _, s := range State(env) {
			state := ExpectedPath{Root: s.Root, Rel: s.Rel}
			for _, x := range Expected(env) {
				if x.Root != s.Root {
					continue
				}
				if x.Match(x.Root, s.Root+"/"+s.Rel) {
					t.Errorf("%s/%s is both state and expected (%s)", s.Root, s.Rel, x.Rel)
				}
				// The expected name with its "*" as nothing and as a
				// letter: .tmp* stands for .tmp and .tmpx.
				for _, fill := range []string{"", "x"} {
					if name := strings.ReplaceAll(x.Rel, "*", fill); state.Match(s.Root, s.Root+"/"+name) {
						t.Errorf("state %s/%s matches %s, which is expected (%s)", s.Root, s.Rel, name, x.Rel)
					}
				}
			}
		}
	}
}

// Codex's .tmp, where it stages the plugins and marketplaces a codex
// outside the wall installs, is no state of any harness, and neither is
// .tmp* nor a name it matches: a walled turn could put the folder aside
// and leave its own in its place (reported privately 2026-12-14).
func TestCodexPluginStagingIsNotState(t *testing.T) {
	for _, env := range [][]string{{"HOME=/Users/me"}, {"HOME=/Users/me", "CODEX_HOME=/c"}} {
		root, below := "/Users/me", ".codex/"
		if len(env) > 1 {
			root, below = "/c", ""
		}
		for _, s := range State(env) {
			state := ExpectedPath{Root: s.Root, Rel: s.Rel}
			for _, name := range []string{".tmp", ".tmp/plugins", ".tmp/marketplaces", ".tmpAbC123"} {
				if state.Match(root, root+"/"+below+name) {
					t.Errorf("state %s/%s lets a turn write %s", s.Root, s.Rel, name)
				}
			}
		}
		if !slices.ContainsFunc(Expected(env), func(x ExpectedPath) bool { return x.Match(root, root+"/"+below+".tmp/plugins") }) {
			t.Errorf("codex's .tmp is not expected in %v", env)
		}
	}
}
