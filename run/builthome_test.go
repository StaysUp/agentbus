package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
)

const builtAgent = ids.AgentID("a_0123456789abcdef")

func envOf(env []string) map[string]string {
	m := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	return m
}

// A claude agent made from 0.7.8 on, on the tool's own login, runs in a
// home of its own that holds no login: the tool reads the machine's login
// (its store variable set and empty) with its config in the home, the
// machine's credential variables gone, and its memory files are written.
// An agent saved before, in the same home, still needs a login of the
// home's own.
func TestBuiltHomeOnTheMachinesLogin(t *testing.T) {
	e := homeLoginEngine(t)
	e.cfg.RunnerName = func() string { return "build-box" }
	claude, _ := harness.Get("claude")
	host := []string{"HOME=/u", "CLAUDE_SECURESTORAGE_CONFIG_DIR=/elsewhere", "CLAUDE_CODE_OAUTH_TOKEN=machine"}
	set := e.setUpAgentHome(builtAgent, claude, host,
		homeTurn{ownLogin: true, login: harness.AgentLoginMachine, memory: map[string]string{"CLAUDE.md": "rules"}}, nil)
	if set.why != "" || set.signInWhy != "" || set.memoryWhy != "" {
		t.Fatalf("refused: %q %q %q", set.why, set.signInWhy, set.memoryWhy)
	}
	m := envOf(set.env)
	if v, ok := m["CLAUDE_SECURESTORAGE_CONFIG_DIR"]; !ok || v != "" {
		t.Errorf("store %q (set %v), want set and empty", v, ok)
	}
	if m["CLAUDE_CONFIG_DIR"] != filepath.Join(set.dir, ".claude") {
		t.Errorf("config folder %q", m["CLAUDE_CONFIG_DIR"])
	}
	if _, ok := m["CLAUDE_CODE_OAUTH_TOKEN"]; ok {
		t.Error("the machine's token variable reached the turn")
	}
	if b, _ := os.ReadFile(filepath.Join(set.dir, ".claude", "CLAUDE.md")); string(b) != "rules" || len(set.placed.Written) != 1 {
		t.Errorf("memory file %q, written %v", b, set.placed.Written)
	}
	if _, err := os.Lstat(filepath.Join(set.dir, ".claude", ".credentials.json")); err == nil {
		t.Error("a login file in the home")
	}
	old := e.setUpAgentHome(builtAgent, claude, host, homeTurn{ownLogin: true}, nil)
	if old.signInWhy != NotSignedInHome(claude.Info(), "build-box") {
		t.Errorf("an agent saved before ran with no login of its home's own: %q", old.signInWhy)
	}
}

// An agent made from 0.7.8 on, on a key, never reaches the machine's
// login, with or without the box: every store its tool could find a login
// in points into its home and every login variable of the runner's is gone.
// The same holds for a turn control did not pin on the tool's own login,
// whatever the agent's login says.
func TestBuiltKeyHomeNeverTheMachinesLogin(t *testing.T) {
	for _, name := range []string{"claude", "codex", "agy"} {
		for _, login := range []string{harness.AgentLoginNone, harness.AgentLoginMachine, harness.AgentLoginHome} {
			e := homeLoginEngine(t)
			h, _ := harness.Get(name)
			i := h.Info()
			host := []string{"HOME=/u", "PATH=/bin"}
			for _, k := range i.HomeLogin.Clear {
				host = append(host, k+"=machine-value")
			}
			for k := range i.HomeLogin.Stores {
				host = append(host, k+"=")
			}
			set := e.setUpAgentHome(builtAgent, h, host, homeTurn{login: login}, nil)
			if set.why != "" || set.signInWhy != "" {
				t.Fatalf("%s %s: refused %q %q", name, login, set.why, set.signInWhy)
			}
			m := envOf(set.env)
			for k, rel := range i.HomeLogin.Stores {
				if m[k] != filepath.Join(set.dir, rel) {
					t.Errorf("%s %s: store %s is %q, want in the home", name, login, k, m[k])
				}
			}
			for _, k := range i.HomeLogin.Clear {
				if v, ok := m[k]; ok {
					t.Errorf("%s %s: %s still %q", name, login, k, v)
				}
			}
		}
	}
}

// A home made from 0.7.8 on gets nothing of the person's: no home_files,
// even where HOME moves into it (agy). An agent saved before still gets
// them, as today.
func TestBuiltHomeTakesNoHomeFiles(t *testing.T) {
	for _, login := range []string{"", harness.AgentLoginNone} {
		e := homeLoginEngine(t)
		e.cfg.UserHome = t.TempDir()
		if err := os.WriteFile(filepath.Join(e.cfg.UserHome, ".gitconfig"), []byte("[user]\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		agy, _ := harness.Get("agy")
		set := e.setUpAgentHome(builtAgent, agy, []string{"HOME=" + e.cfg.UserHome}, homeTurn{login: login}, []string{"~/.gitconfig"})
		if set.why != "" || set.grantsWhy != "" || !set.moved {
			t.Fatalf("login %q: %q %q moved %v", login, set.why, set.grantsWhy, set.moved)
		}
		_, err := os.Lstat(filepath.Join(set.dir, ".gitconfig"))
		if copied := err == nil; copied != (login == "") {
			t.Errorf("login %q: the person's .gitconfig in the home: %v", login, copied)
		}
	}
}

// Memory files that cannot be written stop the turn, in fixed words.
func TestBuiltHomeMemoryRefused(t *testing.T) {
	e := homeLoginEngine(t)
	claude, _ := harness.Get("claude")
	set := e.setUpAgentHome(builtAgent, claude, nil, homeTurn{login: harness.AgentLoginNone, memory: map[string]string{"../x.md": "x"}}, nil)
	if !strings.HasPrefix(set.memoryWhy, "the agent's memory files could not be written: ") || set.env != nil {
		t.Errorf("memoryWhy %q env %v", set.memoryWhy, set.env)
	}
}

func TestBuiltLogin(t *testing.T) {
	for _, c := range []struct {
		built bool
		login string
		own   bool
		want  string
	}{
		{false, harness.AgentLoginMachine, true, ""},
		{true, harness.AgentLoginMachine, true, harness.AgentLoginMachine},
		{true, harness.AgentLoginHome, true, harness.AgentLoginHome},
		{true, harness.AgentLoginMachine, false, harness.AgentLoginNone},
		{true, harness.AgentLoginNone, false, harness.AgentLoginNone},
	} {
		if got := builtLogin(c.built, c.login, c.own); got != c.want {
			t.Errorf("%+v: %q", c, got)
		}
	}
}
