package harness

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Each harness's State is its state and never its config, nor a folder
// whose files run later outside a wall: what a walled turn may write in the
// person's home. Every entry is relative and clean, and a pattern only in
// its last part, with "*" alone. State joins them to the home, each once.
func TestStateIsNeverConfig(t *testing.T) {
	never := []string{"settings.json", "config.toml", "auth.json", "AGENTS.md", "CLAUDE.md", "plugins", "hooks", "commands",
		"agents", "rules", "bin", "session-env", "shell-snapshots", ".claude.json", "antigravity-oauth-token", ".credentials.json"}
	for _, h := range All() {
		for _, rel := range stateRels(h) {
			if filepath.IsAbs(rel) || filepath.Clean(rel) != rel || strings.HasPrefix(rel, "..") {
				t.Errorf("%s: state %q is not a clean relative path", h.Info().Name, rel)
			}
			if strings.ContainsAny(filepath.Dir(rel), "*?[]") || strings.ContainsAny(filepath.Base(rel), "?[]") || strings.Trim(filepath.Base(rel), "*") == "" {
				t.Errorf("%s: state %q has a pattern the wall does not take", h.Info().Name, rel)
			}
			for _, part := range strings.Split(rel, "/") {
				if slices.Contains(never, part) {
					t.Errorf("%s: state %q names %s", h.Info().Name, rel, part)
				}
			}
			if rel == ".local/bin" || strings.HasPrefix(rel, ".local/bin/") {
				t.Errorf("%s: state %q is on PATH", h.Info().Name, rel)
			}
		}
	}
	got := State([]string{"HOME=/h"})
	for _, want := range []StatePath{{"/h", ".claude/sessions", false}, {"/h", ".codex/logs_*.sqlite*", false}, {"/h", ".codex/installation_id", true}} {
		if !slices.Contains(got, want) {
			t.Errorf("State lacks %v: %v", want, got)
		}
	}
	seen := map[StatePath]bool{}
	for _, p := range got {
		if seen[p] {
			t.Errorf("State lists %v twice", p)
		}
		seen[p] = true
	}
}

// stateRels is each of h's State as a path relative to the home when no
// variable is set: Default joined to each path.
func stateRels(h Harness) []string {
	var out []string
	for _, d := range h.Info().State {
		if filepath.IsAbs(d.Default) || filepath.Clean(d.Default) != d.Default || strings.HasPrefix(d.Default, "..") {
			out = append(out, d.Default)
		}
		for _, p := range append(append([]string{}, d.Paths...), d.Files...) {
			out = append(out, filepath.Join(d.Default, p))
		}
	}
	return out
}

// A folder a variable moves keeps the harness's state wherever the
// variable puts it, as the turn's agent runs with it: CODEX_HOME,
// CLAUDE_CONFIG_DIR, XDG_DATA_HOME (found in review 2026-12-07,
// t_be441d7bc08a9c3d and t_45380dd238dd5747). What no variable moves stays
// in the home. Empty or relative, a variable moves nothing.
func TestStateFollowsItsVariable(t *testing.T) {
	got := State([]string{"HOME=/h", "CODEX_HOME=/cx", "CLAUDE_CONFIG_DIR=/cc", "XDG_DATA_HOME=/xd"})
	for _, want := range []StatePath{{"/cx", "logs_*.sqlite*", false}, {"/cx", "installation_id", true}, {"/cc", "sessions", false},
		{"/h", ".local/state/claude", false}, {"/h", "Library/Caches/claude-cli-nodejs", false}} {
		if !slices.Contains(got, want) {
			t.Errorf("State lacks %v: %v", want, got)
		}
	}
	for _, p := range got {
		if p.Root == "/h" && (strings.HasPrefix(p.Rel, ".codex") || strings.HasPrefix(p.Rel, ".claude/") || strings.HasPrefix(p.Rel, ".local/share")) {
			t.Errorf("state %v is in the home, though its variable moves it", p)
		}
	}
	for _, v := range []string{"", "rel/dir"} {
		if got := State([]string{"HOME=/h", "CODEX_HOME=" + v}); !slices.Contains(got, StatePath{"/h", ".codex/installation_id", true}) {
			t.Errorf("CODEX_HOME=%q moved codex's state: %v", v, got)
		}
	}
}

// Every state folder inside a harness's config folder names the variable
// that moves that folder (ConfigEnv): a folder that did not was left in the
// home when the person moved it (CODEX_HOME, found in review 2026-12-07).
func TestStateInTheConfigFolderNamesItsVariable(t *testing.T) {
	for _, h := range All() {
		i := h.Info()
		if i.ConfigEnv == "" || i.ConfigDir == "" {
			continue
		}
		for _, d := range i.State {
			if (d.Default == i.ConfigDir || strings.HasPrefix(d.Default, i.ConfigDir+"/")) && d.Env != i.ConfigEnv {
				t.Errorf("%s: state folder %s is in its config folder, which %s moves, and names %q", i.Name, d.Default, i.ConfigEnv, d.Env)
			}
		}
	}
}

// Only agy runs in the session's home in a wall, and it links only its own
// login file there.
func TestOnlyAgyRunsInTheSessionsHome(t *testing.T) {
	for _, h := range All() {
		i := h.Info()
		if i.WallHome != (i.Name == "agy") {
			t.Errorf("%s: WallHome %v", i.Name, i.WallHome)
		}
		if i.Name == "agy" && !slices.Equal(i.HomeLinks, []string{".gemini/antigravity-cli/antigravity-oauth-token"}) {
			t.Errorf("agy links %v", i.HomeLinks)
		}
		if i.Name != "agy" && len(i.HomeLinks) != 0 {
			t.Errorf("%s links %v", i.Name, i.HomeLinks)
		}
	}
}

// Every root State gives is an anchor: HOME, or a variable's value as set,
// never a folder below HOME, so the wall checks every part below it for
// links, the default folder included (found in review 2026-12-07,
// t_e1c5c78e933fcc0e: a ~/.claude linked to a project was trusted as root).
func TestStateRootsAreAnchors(t *testing.T) {
	for _, p := range State([]string{"HOME=/h"}) {
		if p.Root != "/h" {
			t.Errorf("state %v is rooted below HOME", p)
		}
	}
	set := map[string]bool{"/h": true, "/cx": true, "/cc": true, "/xd": true}
	for _, p := range State([]string{"HOME=/h", "CODEX_HOME=/cx", "CLAUDE_CONFIG_DIR=/cc", "XDG_DATA_HOME=/xd"}) {
		if !set[p.Root] {
			t.Errorf("state %v is rooted at neither HOME nor a variable's value", p)
		}
	}
}

// What a codex or Claude outside the wall reads later as instructions or
// runs stays refused: codex's thread queue (it starts queued turns) and
// session rollouts (a resume trusts their instructions), found in review
// 2026-12-07, t_09c6b42ad3d72648; shell snapshots, plugins, Claude's MCP
// discovery state and codex's PATH aliases, seen refused in a live check
// the same day; codex's memories (put in its later prompts) and Claude's
// transcripts (a `claude --resume` outside the wall trusts them), his call
// the same day; codex's goals (put in continuation prompts) and state
// database (its rollout_path picks what a resume reads), found in review
// t_3bf32ff75429c2f0 and measured not needed (t_3528ceba0e936fdf); Claude's
// cache (it helps choose which memory loads, t_f660b85a280efe97; measured
// not needed, t_b77523122808e27c) and OpenCode's storage (a 1.x trusts its
// messages and permission rules; 2.1.1 never writes it).
func TestStateNeverHoldsWhatRunsOrInstructsLater(t *testing.T) {
	for _, p := range State([]string{"HOME=/h"}) {
		for _, never := range []string{".codex/queue_", ".codex/sessions", ".codex/memories_", ".codex/goals_", ".codex/state_", ".codex/shell_snapshots", ".codex/tmp",
			".claude/projects", ".claude/cache", ".claude/plugins", ".claude/shell-snapshots", ".claude/state",
			".local/share/opencode/storage"} {
			if strings.HasPrefix(p.Rel, never) {
				t.Errorf("state %v is a path that stays refused (%s)", p, never)
			}
		}
	}
}

// OpenCode's state goes to a folder of the session's own in a wall, through
// the two variables opencode 2.1.1 reads (packages/util/src/global-roots.ts):
// XDG_DATA_HOME, which holds opencode/opencode.db, log, repos and its
// snapshots, and XDG_STATE_HOME, which holds its locks. Nothing of the
// person's ~/.local/share/opencode or ~/.local/state/opencode is on the
// allow-list, so their opencode.db, which their own opencode trusts (its
// permission rules and any login it imported), is never written.
func TestOpenCodeStateIsTheSessions(t *testing.T) {
	h, ok := Get("opencode")
	if !ok {
		t.Fatal("no opencode")
	}
	got := SessionStateEnv(h.Info(), "/s/sess.state")
	want := []string{"XDG_DATA_HOME=/s/sess.state/.local/share", "XDG_STATE_HOME=/s/sess.state/.local/state"}
	if !slices.Equal(got, want) {
		t.Fatalf("opencode's session state env %q, want %q", got, want)
	}
	// opencode's own layout below them: its data folder is $XDG_DATA_HOME/
	// opencode, its database opencode.db there (cli/src/database-path.ts).
	if db := filepath.Join(strings.TrimPrefix(got[0], "XDG_DATA_HOME="), "opencode", "opencode.db"); db != "/s/sess.state/.local/share/opencode/opencode.db" {
		t.Fatalf("opencode.db would be at %s", db)
	}
	for _, env := range [][]string{{"HOME=/h"}, {"HOME=/h", "XDG_DATA_HOME=/xd", "XDG_STATE_HOME=/xs"}} {
		for _, p := range State(env) {
			if strings.Contains(p.Rel, "opencode") || p.Root == "/xd" || p.Root == "/xs" {
				t.Errorf("the person's opencode state %v is on the allow-list", p)
			}
		}
	}
}

// A Session folder holds no login or config, and has a variable to move it:
// it is never the harness's config folder or under it, and each has an Env.
func TestSessionStateIsNeverLoginOrConfig(t *testing.T) {
	for _, h := range All() {
		i := h.Info()
		for _, d := range i.State {
			if !d.Session {
				continue
			}
			if d.Env == "" {
				t.Errorf("%s: session state folder %s has no variable", i.Name, d.Default)
			}
			if d.Env == i.ConfigEnv || d.Env == "XDG_CONFIG_HOME" || d.Env == "HOME" ||
				(i.ConfigDir != "" && (d.Default == i.ConfigDir || strings.HasPrefix(i.ConfigDir, d.Default+"/") && d.Default == ".config")) {
				t.Errorf("%s: session state folder %s (%s) is its config", i.Name, d.Default, d.Env)
			}
		}
	}
}

// A walled turn makes only its own harness's state (StateOf): codex's
// installation_id is codex's, never claude's, and State is every harness's
// StateOf (found in review on #328).
func TestStateOfIsTheHarnessOwn(t *testing.T) {
	env := []string{"HOME=/h"}
	id := StatePath{Root: "/h", Rel: ".codex/installation_id", File: true}
	var all []StatePath
	for _, h := range All() {
		own := StateOf(h.Info(), env)
		if got := slices.Contains(own, id); got != (h.Info().Name == "codex") {
			t.Errorf("%s: StateOf holds codex's installation_id %v", h.Info().Name, got)
		}
		for _, p := range own {
			if !slices.Contains(all, p) {
				all = append(all, p)
			}
		}
	}
	if got := State(env); !slices.Equal(got, all) {
		t.Errorf("State %v, want every harness's StateOf %v", got, all)
	}
	// A relative CODEX_HOME is below codex's working folder, not HOME: its
	// own state there is not known, so none is made, while State still
	// lists HOME's (found in review on #328). An empty one is HOME's.
	codex, _ := Get("codex")
	if got := StateOf(codex.Info(), []string{"HOME=/h", "CODEX_HOME=rel"}); len(got) != 0 {
		t.Errorf("StateOf codex with a relative CODEX_HOME: %v, want none", got)
	}
	if got := State([]string{"HOME=/h", "CODEX_HOME=rel"}); !slices.Contains(got, id) {
		t.Errorf("State with a relative CODEX_HOME lacks %v: %v", id, got)
	}
	if got := StateOf(codex.Info(), []string{"HOME=h"}); len(got) != 0 {
		t.Errorf("StateOf codex below a relative HOME: %v, want none", got)
	}
	if got := StateOf(codex.Info(), []string{"HOME=/h", "CODEX_HOME="}); !slices.Contains(got, id) {
		t.Errorf("StateOf codex with an empty CODEX_HOME lacks %v: %v", id, got)
	}
}
