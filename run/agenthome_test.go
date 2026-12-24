package run

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/homefiles"
	"github.com/staysup/agentbus/ids"
)

// An agent's home is made once, with its record, and used by every later
// turn; a folder there without the runner's record is never used and never
// removed (DESIGN_packages 16.12 test 9).
func TestAgentHomeIsMadeOnceAndAPlantedOneIsLeft(t *testing.T) {
	state, work := t.TempDir(), t.TempDir()
	e := &Engine{cfg: Config{HomesMade: filepath.Join(state, "homes-made"), AgentHomes: filepath.Join(work, "agents")}}
	dir, why := e.makeAgentHome("a_0123456789abcdef")
	if why != "" || dir != filepath.Join(work, "agents", "a_0123456789abcdef") {
		t.Fatalf("first: %q %q", dir, why)
	}
	if err := os.WriteFile(filepath.Join(dir, "kept"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if again, why := e.makeAgentHome("a_0123456789abcdef"); why != "" || again != dir {
		t.Fatalf("again: %q %q", again, why)
	}
	if _, err := os.Stat(filepath.Join(dir, "kept")); err != nil {
		t.Errorf("the home was made again: %v", err)
	}
	planted := filepath.Join(work, "agents", "a_fedcba9876543210")
	if err := os.MkdirAll(planted, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, why := e.makeAgentHome("a_fedcba9876543210"); why != agentHomeGone {
		t.Errorf("a planted folder: %q", why)
	}
	if _, err := os.Stat(planted); err != nil {
		t.Errorf("the planted folder was removed: %v", err)
	}
	// A link in the home's place, with a record, is not a home either.
	link := ids.AgentID("a_1111111111111111")
	if err := os.WriteFile(e.agentHomeRecord(link), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(work, "agents", string(link))); err != nil {
		t.Fatal(err)
	}
	if _, why := e.makeAgentHome(link); why != agentHomeGone {
		t.Errorf("a link in the home's place: %q", why)
	}
	// A runner with no agents' homes refuses.
	if _, why := (&Engine{}).makeAgentHome("a_0123456789abcdef"); why != noAgentHomes {
		t.Errorf("no agents' homes: %q", why)
	}
}

// Each harness is pointed at the agent's home by its own switch, as data:
// claude by CLAUDE_CONFIG_DIR with its login variable, codex by CODEX_HOME
// with auth.json linked to the person's, and a harness with no variable
// (agy) by HOME. HOME stays for the first two. The login is reached only on
// the tool's own login, and never through a link in the home of a harness
// that keeps a login there (2026-12-22: agy's home login): agy's login file
// and 1.6.1 marker, which a session's home still links, are not linked.
func TestInAgentHomeUsesEachHarnessSwitch(t *testing.T) {
	real := t.TempDir()
	for _, f := range []string{".codex/auth.json", ".gemini/antigravity-cli/antigravity-oauth-token", ".gemini/antigravity-unified-session"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(real, f)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(real, f), []byte("login"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	base := []string{"HOME=" + real, "XDG_CONFIG_HOME=" + real + "/.config", "CLAUDE_CONFIG_DIR=" + real + "/.claude"}
	for _, own := range []bool{true, false} {
		for _, name := range []string{"claude", "codex", "agy"} {
			h, _ := harness.Get(name)
			home := t.TempDir()
			env, moved, err := inAgentHome(home, real, h, base, own)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if moved != (name == "agy") {
				t.Errorf("%s: HOME moved %v", name, moved)
			}
			want := real
			if name == "agy" {
				want = home
			}
			if v := envValue(env, "HOME"); v != want {
				t.Errorf("%s: HOME %q, want %q", name, v, want)
			}
			if i := h.Info(); i.ConfigEnv != "" && envValue(env, i.ConfigEnv) != filepath.Join(home, i.ConfigDir) {
				t.Errorf("%s: %s %q", name, i.ConfigEnv, envValue(env, i.ConfigEnv))
			}
			_, secure := envSet(env, "CLAUDE_SECURESTORAGE_CONFIG_DIR")
			if secure != (own && name == "claude") {
				t.Errorf("%s own=%v: login variable set %v", name, own, secure)
			}
			links := map[string]string{}
			for _, l := range h.Info().HomeLinks {
				links[l] = filepath.Join(real, l)
			}
			// Round 4: LocalLoginLinks never go in the agent's home; a turn
			// on the person's login gets them in a folder of its own
			// (newLoginFolder).
			for _, l := range h.Info().LocalLoginLinks {
				if _, err := os.Lstat(filepath.Join(home, l)); err == nil {
					t.Errorf("%s: %s is in the agent's home", name, l)
				}
			}
			if name == "agy" && len(links) == 0 {
				t.Errorf("%s: no login link to hold out", name)
			}
			linked := own && h.Info().HomeLogin == nil
			for _, l := range machineHomeLinks {
				links[l] = filepath.Join(real, l)
			}
			for l, from := range links {
				got, err := os.Readlink(filepath.Join(home, l))
				if linked && (err != nil || got != from) {
					t.Errorf("%s: link %s: %q %v", name, l, got, err)
				}
				if !linked && err == nil {
					t.Errorf("%s own=%v: linked %s into a home that may keep its own login", name, own, l)
				}
			}
			if name == "claude" {
				if fi, err := os.Lstat(filepath.Join(home, ".claude")); err != nil || !fi.IsDir() {
					t.Errorf("claude's config folder in the home: %v", err)
				}
				if ents, _ := os.ReadDir(filepath.Join(home, ".claude")); len(ents) != 0 {
					t.Errorf("claude's config folder holds %d entries, want none: its login is a variable, never a link", len(ents))
				}
			}
		}
	}
}

// A link the agent left in its home never leads the runner out of it.
func TestInAgentHomeFollowsNoLinkOut(t *testing.T) {
	real, home, elsewhere := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.Symlink(elsewhere, filepath.Join(home, ".codex")); err != nil {
		t.Fatal(err)
	}
	codex, _ := harness.Get("codex")
	if err := os.MkdirAll(filepath.Join(real, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, ".codex", "auth.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := inAgentHome(home, real, codex, nil, true); err == nil {
		t.Error("a .codex link out of the home was followed")
	}
	if ents, _ := os.ReadDir(elsewhere); len(ents) != 0 {
		t.Errorf("the runner wrote %d entries out of the home", len(ents))
	}
}

// The local login covers the default place only: a turn's own login folder
// links ~/.codex/auth.json, whatever CODEX_HOME the runner has (his rule,
// 2026-12-17: a login the person keeps elsewhere is theirs).
func TestLocalLoginLinksTheDefaultPlace(t *testing.T) {
	real := t.TempDir()
	if err := os.MkdirAll(filepath.Join(real, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, ".codex", "auth.json"), []byte("default"), 0o600); err != nil {
		t.Fatal(err)
	}
	codex, _ := harness.Get("codex")
	f, err := newLoginFolder(toolsPlace{base: t.TempDir()}, real, codex.Info())
	if err != nil {
		t.Fatal(err)
	}
	defer f.remove()
	if got, err := os.Readlink(filepath.Join(f.path(), ".codex", "auth.json")); err != nil || got != filepath.Join(real, ".codex", "auth.json") {
		t.Errorf("link %q %v, want the default place", got, err)
	}
	if ents, _ := os.ReadDir(filepath.Join(f.path(), ".codex")); len(ents) != 1 {
		t.Errorf("the login folder holds %d entries, want the one link", len(ents))
	}
}

// home_files never fill a harness's config folder in an agent's home, at
// any depth: a granted parent folder (~/.config/) copies its other files and
// leaves out what is in a config folder (.config/opencode/), and so is a
// file named inside one (found in review 2026-12-17).
func TestAgentHomeGrantsLeaveOutConfigAtEveryDepth(t *testing.T) {
	user, home := t.TempDir(), t.TempDir()
	for f, c := range map[string]string{".config/opencode/opencode.json": "{}", ".config/gh/hosts.yml": "gh", ".claude/settings.json": "{}",
		".gitconfig": "git"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(user, f)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(user, f), []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	grants := []string{"~/.config/", "~/.claude/settings.json", "~/.gitconfig"}
	// On a disk that ignores case, ~/.CONFIG is the same folder.
	if _, err := os.Stat(filepath.Join(user, ".CONFIG", "opencode", "opencode.json")); err == nil {
		grants = append(grants, "~/.CONFIG/", "~/.CLAUDE/settings.json")
	}
	err := homefiles.CopyGrantsOutside(home, filepath.Join(t.TempDir(), "record"), user,
		grants, func(string) string { return "" }, harness.InConfig)
	if err != nil {
		t.Fatal(err)
	}
	for f, want := range map[string]bool{".config/gh/hosts.yml": true, ".gitconfig": true, ".config/opencode/opencode.json": false, ".claude/settings.json": false,
		".CONFIG/opencode/opencode.json": false, ".CLAUDE/settings.json": false} {
		if _, err := os.Lstat(filepath.Join(home, f)); (err == nil) != want {
			t.Errorf("%s in the agent's home: %v, want %v", f, err == nil, want)
		}
	}
}

// A grant left out of an agent's home by its name is never looked up: one
// not on this runner (~/.claude/settings.json for an agy agent) does not
// stop the turn (found in review 2026-12-17).
func TestAgentHomeLeftOutGrantNeedNotExist(t *testing.T) {
	user, home := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(user, ".gitconfig"), []byte("git"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := homefiles.CopyGrantsOutside(home, filepath.Join(t.TempDir(), "record"), user,
		[]string{"~/.claude/settings.json", "~/.gitconfig"}, func(string) string { return "" }, harness.InConfig)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(home, ".gitconfig")); err != nil {
		t.Errorf("the other grant: %v", err)
	}
}

// Two first turns of one agent at once, from two sessions, both get its one
// home with its local login linked: neither sees the other's half-made home
// as planted, nor races it on the login's link (found in review 2026-12-17:
// 8 of 32 refused as planted, then symlinkat "file exists"). Each round
// starts every goroutine at once behind a closed channel; no clock.
func TestFirstTurnsAtOnceShareTheAgentHome(t *testing.T) {
	real := t.TempDir()
	if err := os.MkdirAll(filepath.Join(real, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, ".codex", "auth.json"), []byte("login"), 0o600); err != nil {
		t.Fatal(err)
	}
	codex, _ := harness.Get("codex")
	e := &Engine{cfg: Config{HomesMade: filepath.Join(t.TempDir(), "homes-made"), AgentHomes: filepath.Join(t.TempDir(), "agents"), UserHome: real}}
	loginAt := t.TempDir()
	const rounds, n = 50, 32
	for r := range rounds {
		agent := ids.AgentID(fmt.Sprintf("a_%016x", r))
		start := make(chan struct{})
		var wg sync.WaitGroup
		sets := make([]agentHomeSet, n)
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				sets[i] = e.setUpAgentHome(agent, real, codex, []string{"HOME=" + real}, true, false, nil, toolsPlace{base: loginAt})
			}()
		}
		close(start)
		wg.Wait()
		for i, s := range sets {
			if s.why != "" || s.grantsWhy != "" || s.dir != filepath.Join(e.cfg.AgentHomes, string(agent)) {
				t.Fatalf("round %d, turn %d: %+v", r, i, s)
			}
		}
	}
}

// envSet is k's value in env and whether it is there.
func envSet(env []string, k string) (string, bool) {
	for _, kv := range env {
		if len(kv) > len(k) && kv[:len(k)+1] == k+"=" {
			return kv[len(k)+1:], true
		}
	}
	return "", false
}
