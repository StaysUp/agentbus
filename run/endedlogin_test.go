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
