package run

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/harness"
)

// What says that a login changed, for each place one is kept. Where nothing the
// runner may look at says it, the stamp is empty and the login is never marked:
// a mark that no new login could take away would stop every later turn.
func TestLoginStamp(t *testing.T) {
	info := func(name string) harness.Info {
		h, ok := harness.Get(name)
		if !ok {
			t.Fatal(name)
		}
		return h.Info()
	}
	for _, c := range []struct {
		name, tool, goos string
		env              []string
		inHome           bool
		want             string // how the stamp starts, "" for none
	}{
		{"codex's file", "codex", "darwin", nil, false, "file "},
		{"codex's file in a home", "codex", "linux", nil, true, "file "},
		{"claude's file on Linux", "claude", "linux", nil, false, "file "},
		{"agy's login on Linux, which a keyring may hold", "agy", "linux", nil, false, ""},
		{"agy's file in a home on Linux", "agy", "linux", nil, true, "file "},
		{"claude's Keychain item", "claude", "darwin", nil, false, ""},
		{"claude's Keychain item of a home", "claude", "darwin", nil, true, ""},
		{"agy's Keychain item", "agy", "darwin", nil, false, ""},
		{"agy finds no Keychain in a home", "agy", "darwin", nil, true, "file "},
		{"claude's token, in the environment", "claude", "darwin", []string{"CLAUDE_CODE_OAUTH_TOKEN=STANDIN"}, false, "environment "},
		{"codex's token, in the environment", "codex", "linux", []string{"CODEX_ACCESS_TOKEN=STANDIN"}, false, "environment "},
		{"claude's file of another store", "claude", "linux", []string{"CLAUDE_SECURESTORAGE_CONFIG_DIR=/elsewhere"}, false, ""},
		{"another credential there", "claude", "linux", []string{"ANTHROPIC_AUTH_TOKEN=STANDIN"}, false, ""},
		{"an empty one there", "claude", "linux", []string{"ANTHROPIC_AUTH_TOKEN="}, false, "file "},
	} {
		t.Run(c.name, func(t *testing.T) {
			i, home := info(c.tool), t.TempDir()
			dir := filepath.Join(home, i.ConfigDir)
			e := &Engine{began: "0123456789abcdef"}
			if len(c.env) == 0 || strings.HasPrefix(c.want, "file") {
				if got := e.loginStamp(i, c.goos, dir, c.env, c.inHome); got != "" {
					t.Errorf("with no login there: %q", got)
				}
			}
			f := filepath.Join(home, i.HomeLogin.Files[0])
			if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f, []byte("STANDIN"), 0o600); err != nil {
				t.Fatal(err)
			}
			got := e.loginStamp(i, c.goos, dir, c.env, c.inHome)
			if (c.want == "") != (got == "") || !strings.HasPrefix(got, c.want) {
				t.Errorf("stamp %q, want %q", got, c.want)
			}
			if strings.Contains(got, "STANDIN") {
				t.Errorf("the stamp %q holds the login", got)
			}
		})
	}
}

// A person's settings.json may hold a token that Claude Code takes ahead of the
// login the stamp is of, so its change is one of the login. In an agent's own home it
// may not (HomeLogin.Settings), and Codex's config.toml holds none.
func TestLoginStampOfSettings(t *testing.T) {
	token := []string{"CLAUDE_CODE_OAUTH_TOKEN=STANDIN"}
	for _, c := range []struct {
		name, tool string
		env        []string
		inHome     bool
		changes    bool
	}{
		{"claude's file", "claude", nil, false, true},
		{"claude's token, in the environment", "claude", token, false, true},
		{"claude's file in a home", "claude", nil, true, false},
		{"codex's file", "codex", nil, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, _ := harness.Get(c.tool)
			i, home := h.Info(), t.TempDir()
			dir := filepath.Join(home, i.ConfigDir)
			e := &Engine{began: "0123456789abcdef"}
			write := func(f, value string) {
				if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(f, []byte(value), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			write(filepath.Join(home, i.HomeLogin.Files[0]), "STANDIN")
			was := e.loginStamp(i, "linux", dir, c.env, c.inHome)
			for _, value := range []string{"STANDIN", "STANDIN-TWO"} {
				write(filepath.Join(dir, "settings.json"), value)
				got := e.loginStamp(i, "linux", dir, c.env, c.inHome)
				if was == "" || (got != was) != c.changes {
					t.Errorf("settings.json written: %q, then %q, want a change: %v", was, got, c.changes)
				}
				if strings.Contains(got, "STANDIN") {
					t.Errorf("the stamp %q holds the settings", got)
				}
				was = got
			}
		})
	}
}
