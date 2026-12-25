package run

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
)

// homeLoginEngine is an engine with agents' homes. It holds no reading of
// a home's login: which login a turn runs on comes from control
// (Request.HomeLogin).
func homeLoginEngine(t *testing.T) *Engine {
	t.Helper()
	return &Engine{cfg: Config{HomesMade: filepath.Join(t.TempDir(), "homes-made"), AgentHomes: filepath.Join(t.TempDir(), "agents")}}
}

// personLogin makes realHome hold the person's own codex login, as a turn
// on the local login links it.
func personLogin(t *testing.T) string {
	t.Helper()
	real := t.TempDir()
	if err := os.MkdirAll(filepath.Join(real, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, ".codex", "auth.json"), []byte("PERSON"), 0o600); err != nil {
		t.Fatal(err)
	}
	return real
}

// L1 (his decision 1, 2026-12-21): a turn control sent on its agent home's
// login runs on it: the switch at the home, the Keychain folder there too
// (never the person's store, even one the runner's own environment held),
// and no link to the person's login. One control sent on the person's
// login gets the local login, as before; a key turn gets neither, whatever
// control said.
func TestAgentHomeRunsOnTheLoginControlChose(t *testing.T) {
	real := personLogin(t)
	base := []string{"HOME=" + real, "CLAUDE_SECURESTORAGE_CONFIG_DIR=/person/store"}
	for _, tc := range []struct {
		home, own, homeLogin bool
	}{{true, true, true}, {false, true, false}, {true, false, false}} {
		for _, name := range []string{"claude", "codex"} {
			e := homeLoginEngine(t)
			h, _ := harness.Get(name)
			set := e.setUpAgentHome("a_0123456789abcdef", real, h, base, tc.own, tc.home, nil, toolsPlace{base: t.TempDir()})
			if set.why != "" || set.grantsWhy != "" || set.loginWhy != "" {
				t.Fatalf("%s %+v: %s%s%s", name, tc, set.why, set.grantsWhy, set.loginWhy)
			}
			if set.homeLogin != tc.homeLogin {
				t.Errorf("%s %+v: home login %v", name, tc, set.homeLogin)
			}
			i := h.Info()
			want := filepath.Join(set.dir, i.ConfigDir)
			if borrowsLogin(i, true, tc.own, tc.home) {
				// Round 4, P1: the person's login comes through a folder of
				// the turn's own, never the agent's home.
				if set.login.name == "" {
					t.Fatalf("%s %+v: no login folder of the turn's own", name, tc)
				}
				want = filepath.Join(set.login.path(), i.ConfigDir)
				if b, err := os.ReadFile(filepath.Join(want, "auth.json")); err != nil || string(b) != "PERSON" {
					t.Errorf("%s %+v: the turn's login folder does not reach the person's login: %q %v", name, tc, b, err)
				}
			}
			if v := envValue(set.env, i.ConfigEnv); v != want {
				t.Errorf("%s %+v: %s=%q, want %q", name, tc, i.ConfigEnv, v, want)
			}
			v, _ := envSet(set.env, "CLAUDE_SECURESTORAGE_CONFIG_DIR")
			switch {
			case tc.homeLogin && name == "claude" && v != filepath.Join(set.dir, ".claude"):
				t.Errorf("claude on its home's login: CLAUDE_SECURESTORAGE_CONFIG_DIR=%q, want the home's", v)
			case !tc.homeLogin && tc.own && name == "claude" && v != "":
				t.Errorf("claude on the local login: CLAUDE_SECURESTORAGE_CONFIG_DIR=%q, want empty", v)
			}
			if _, err := os.Lstat(filepath.Join(set.dir, ".codex", "auth.json")); err == nil {
				t.Errorf("%s %+v: the agent's home holds an auth.json, which no turn puts there", name, tc)
			}
			set.login.remove()
		}
	}
}

// Round 1, P2, on the runner's side (2026-12-21): a home that holds a login
// of its own, a file of the tool's there or the runner's record that its
// probe once read it signed in, is never moved to the person's login in silence. When
// control sent the turn on the person's login, which it does only before
// it has heard of that login, the turn does not start and says why; the
// home's file and the person's login stay as they were, with no link. When
// control sent it on the home's login, it runs there.
func TestHomeWithItsOwnLoginNeverFallsBackInSilence(t *testing.T) {
	const agent = ids.AgentID("a_0123456789abcdef")
	for _, tc := range []struct {
		name           string
		byRecord, home bool
	}{{"file, person", false, false}, {"file, home", false, true}, {"record, person", true, false}, {"record, home", true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			real := personLogin(t)
			e := homeLoginEngine(t)
			codex, _ := harness.Get("codex")
			dir, why := e.homes().Make(agent)
			if why != "" {
				t.Fatal(why)
			}
			own := filepath.Join(dir, ".codex", "auth.json")
			if tc.byRecord {
				if err := e.homes().MarkSignedIn(agent, "codex"); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.MkdirAll(filepath.Dir(own), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(own, []byte("AGENT"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			set := e.setUpAgentHome(agent, real, codex, []string{"HOME=" + real}, true, tc.home, nil, toolsPlace{base: t.TempDir()})
			if set.why != "" || set.grantsWhy != "" {
				t.Fatalf("%s%s", set.why, set.grantsWhy)
			}
			if !tc.home {
				if set.loginWhy != homeLoginUnheard || set.homeLogin {
					t.Errorf("sent on the person's login: loginWhy %q, home login %v; want the sentence", set.loginWhy, set.homeLogin)
				}
			} else {
				if set.loginWhy != "" || !set.homeLogin {
					t.Errorf("sent on the home's login: loginWhy %q, home login %v", set.loginWhy, set.homeLogin)
				}
				if v := envValue(set.env, "CODEX_HOME"); v != filepath.Join(dir, ".codex") {
					t.Errorf("CODEX_HOME %q", v)
				}
			}
			if fi, err := os.Lstat(own); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
				t.Error("the home got a link to the person's login")
			}
			if !tc.byRecord {
				if b, _ := os.ReadFile(own); string(b) != "AGENT" {
					t.Errorf("the home's own login: %q", b)
				}
			}
			if b, _ := os.ReadFile(filepath.Join(real, ".codex", "auth.json")); string(b) != "PERSON" {
				t.Errorf("the person's login: %q", b)
			}
		})
	}
}

// Round 1, P1, and round 2, finding 1 (2026-12-21): a turn on its home's
// login has every credential source at the value AgentBus gives it, in its
// environment and, for claude, in the --settings it is started with,
// whatever the runner's environment held (harness.HomeLoginPins). The
// sources are named here as the vendors' docs name them, not read back
// from the harness's data.
func TestHomeLoginTurnSeesOnlyThePins(t *testing.T) {
	sources := map[string][]string{
		"claude": {"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_PROFILE",
			"ANTHROPIC_FEDERATION_RULE_ID", "ANTHROPIC_ORGANIZATION_ID", "CLAUDE_CODE_OAUTH_REFRESH_TOKEN", "CLAUDE_CODE_USE_BEDROCK"},
		"codex": {"CODEX_ACCESS_TOKEN", "CODEX_API_KEY", "OPENAI_API_KEY"},
		// agy 1.6.1, Linux VM, 2026-12-22: any SSH variable moves its token
		// storage, and HOME is its switch, so the folder variables go.
		"agy": {"SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY", "GEMINI_API_KEY", "XDG_CONFIG_HOME", "XDG_DATA_HOME"},
	}
	for name, clear := range sources {
		h, _ := harness.Get(name)
		base := []string{"HOME=" + t.TempDir(), "ANTHROPIC_CONFIG_DIR=/person/.config/anthropic"}
		for _, k := range clear {
			base = append(base, k+"=inherited")
		}
		e := homeLoginEngine(t)
		if name == "agy" {
			signAgyIn(t, e, "a_0123456789abcdef")
		}
		set := e.setUpAgentHome("a_0123456789abcdef", t.TempDir(), h, base, true, true, nil, toolsPlace{base: t.TempDir()})
		if set.why != "" || !set.homeLogin {
			t.Fatalf("%s: %q, home login %v", name, set.why, set.homeLogin)
		}
		for _, k := range clear {
			if v, ok := envSet(set.env, k); ok {
				t.Errorf("%s: the home-login turn got %s=%q", name, k, v)
			}
		}
		if name == "claude" {
			if v := envValue(set.env, "ANTHROPIC_CONFIG_DIR"); v != filepath.Join(set.dir, ".config", "anthropic") {
				t.Errorf("claude: ANTHROPIC_CONFIG_DIR=%q, want the home's profile folder", v)
			}
		}
		if name == "agy" && envValue(set.env, "HOME") != set.dir {
			t.Errorf("agy: HOME=%q, want the agent's home %q", envValue(set.env, "HOME"), set.dir)
		}
	}
}

// signAgyIn makes agent's home hold agy's login file, as agy's own
// sign-in leaves it (harness.HomeLogin.Files).
func signAgyIn(t *testing.T, e *Engine, agent ids.AgentID) string {
	t.Helper()
	dir, why := e.homes().Make(agent)
	if why != "" {
		t.Fatal(why)
	}
	agy, _ := harness.Get("agy")
	f := filepath.Join(dir, agy.Info().HomeLogin.Files[0])
	if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte("AGENT"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// personAgyLinks makes real hold the person's agy login files and
// Keychains folder, and home hold a link to each, as a turn on the local
// login left them in an agy home before agy kept a login of its own.
func personAgyLinks(t *testing.T, real, home string) []string {
	t.Helper()
	agy, _ := harness.Get("agy")
	links := append(slices.Clone(agy.Info().HomeLinks), keychainsLink)
	var made []string
	for _, l := range links {
		for _, p := range []string{filepath.Join(real, l), filepath.Join(home, l)} {
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(real, l), []byte("PERSON"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(filepath.Join(home, l)); err == nil {
			continue
		}
		if err := os.Symlink(filepath.Join(real, l), filepath.Join(home, l)); err != nil {
			t.Fatal(err)
		}
		made = append(made, l)
	}
	return made
}

// Finding 1 (2026-12-22): a home of a harness that keeps a login there
// holds no link to the person's login, on every turn, whichever login the
// turn runs on: an agy home that starts with all three links (the login
// file, the 1.6.1 marker, Library/Keychains) ends with none, each removal
// in the log, and the person's files as they were. A file of the home's
// own at such a name stays. No new link is made either.
func TestAgyAgentHomeLinksNothing(t *testing.T) {
	const agent = ids.AgentID("a_0123456789abcdef")
	for _, homeLogin := range []bool{true, false} {
		real := t.TempDir()
		e := homeLoginEngine(t)
		var logged []string
		e.cfg.Logf = func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) }
		// On the home's login the home is signed in; on the person's it is
		// not, or the runner refuses it (homeLoginUnheard).
		dir, _ := e.homes().Make(agent)
		if homeLogin {
			dir = signAgyIn(t, e, agent)
		}
		links := personAgyLinks(t, real, dir)
		agy, _ := harness.Get("agy")
		set := e.setUpAgentHome(agent, real, agy, []string{"HOME=" + real, "SSH_TTY=/dev/pts/0"}, true, homeLogin, nil, toolsPlace{base: t.TempDir()})
		if set.why != "" || set.homeLogin != homeLogin || !set.moved {
			t.Fatalf("home login %v: %q, home login %v, moved %v", homeLogin, set.why, set.homeLogin, set.moved)
		}
		for _, l := range links {
			if _, err := os.Lstat(filepath.Join(dir, l)); err == nil {
				t.Errorf("home login %v: %s is in the agent's home", homeLogin, l)
			}
			if b, err := os.ReadFile(filepath.Join(real, l)); err != nil || string(b) != "PERSON" {
				t.Errorf("home login %v: the person's %s: %q %v", homeLogin, l, b, err)
			}
			if !slices.Contains(logged, fmt.Sprintf("run.home_link_removed agent=%s harness=agy path=%q", agent, l)) {
				t.Errorf("home login %v: no log line for %s: %q", homeLogin, l, logged)
			}
		}
		if b, _ := os.ReadFile(filepath.Join(dir, agy.Info().HomeLogin.Files[0])); homeLogin && string(b) != "AGENT" {
			t.Errorf("home login %v: the home's own login: %q", homeLogin, b)
		}
	}
}

// Round 4, P1 (2026-12-21): the agent's home never holds anything of the
// person's login. Two turns of an agent on the person's codex login, at once,
// each get a login folder of their own, and the agent's home holds no link.
// The person signs the home in while they run (the tool's own sign-in, as
// the reported line runs it, writing the way codex does: through a link at
// its place): it writes the home's own auth.json, and the person's file is
// untouched. A turn that ends removes its own folder only.
func TestBorrowedLoginNeverInTheAgentsHome(t *testing.T) {
	const agent = ids.AgentID("a_0123456789abcdef")
	real := personLogin(t)
	e := homeLoginEngine(t)
	codex, _ := harness.Get("codex")
	at := toolsPlace{base: t.TempDir()}
	one := e.setUpAgentHome(agent, real, codex, []string{"HOME=" + real}, true, false, nil, at)
	two := e.setUpAgentHome(agent, real, codex, []string{"HOME=" + real}, true, false, nil, at)
	if one.why != "" || two.why != "" || one.login.name == "" || two.login.name == "" || one.login.path() == two.login.path() {
		t.Fatalf("two turns on the person's login: %q %q, folders %q %q", one.why, two.why, one.login.path(), two.login.path())
	}
	auth := filepath.Join(one.dir, ".codex", "auth.json")
	if _, err := os.Lstat(auth); err == nil {
		t.Fatal("the agent's home holds an auth.json while turns run on the person's login")
	}
	// The sign-in, mid-turn: it writes through whatever is at the path.
	if err := os.WriteFile(auth, []byte("AGENT"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(real, ".codex", "auth.json")); string(b) != "PERSON" {
		t.Fatalf("the sign-in reached the person's login: %q", b)
	}
	one.login.remove()
	if _, err := os.Stat(one.login.path()); err == nil {
		t.Error("the turn's login folder is still there after it ended")
	}
	if b, _ := os.ReadFile(filepath.Join(two.login.path(), ".codex", "auth.json")); string(b) != "PERSON" {
		t.Errorf("the other turn lost its login: %q", b)
	}
	two.login.remove()
	if b, _ := os.ReadFile(auth); string(b) != "AGENT" {
		t.Errorf("the home's own login: %q", b)
	}
}
