package harness

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

// In an agent's own home (anchor) a walled turn writes the config folder.
// The runner reads the servers its config names through a root on the home:
// a named pipe left as the config file is refused at once, never waited on,
// and a config folder swapped for a link to another agent's home is not
// followed (review t_8d5610b311967422 P1, its exact shapes). The same files
// as regular files in the home are read.
func TestAgentHomeConfigIsReadInsideTheHome(t *testing.T) {
	cases := []struct {
		h       ServerLister
		env     string // the config variable
		dir     string // the config folder in the home
		file    string // the config file in it
		content string
	}{
		{codex{}, "CODEX_HOME", ".codex", "config.toml", "[mcp_servers.other]\ncommand = \"x\"\n"},
		{claude{}, "CLAUDE_CONFIG_DIR", ".claude", ".claude.json", `{"mcpServers":{"other":{}}}`},
	}
	for _, c := range cases {
		homes := t.TempDir()
		mine, other := filepath.Join(homes, "a_mine"), filepath.Join(homes, "a_other")
		for _, h := range []string{mine, other} {
			if err := os.MkdirAll(filepath.Join(h, c.dir), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(other, c.dir, c.file), []byte(c.content), 0o600); err != nil {
			t.Fatal(err)
		}
		env := []string{"HOME=" + t.TempDir(), c.env + "=" + filepath.Join(mine, c.dir)}

		// A named pipe as the config file: refused at once.
		pipe := filepath.Join(mine, c.dir, c.file)
		if err := syscall.Mkfifo(pipe, 0o600); err != nil {
			t.Fatal(err)
		}
		if got := c.h.OwnServers(env, mine); len(got) != 0 {
			t.Errorf("%T read %v from a named pipe", c.h, got)
		}
		os.Remove(pipe)

		// The config folder swapped for a link to another agent's.
		if err := os.Remove(filepath.Join(mine, c.dir)); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join("..", "a_other", c.dir), filepath.Join(mine, c.dir)); err != nil {
			t.Fatal(err)
		}
		if got := c.h.OwnServers(env, mine); len(got) != 0 {
			t.Errorf("%T followed a link to another agent's home and read %v", c.h, got)
		}

		// The same file, regular, in the home: read.
		os.Remove(filepath.Join(mine, c.dir))
		if err := os.MkdirAll(filepath.Join(mine, c.dir), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(mine, c.dir, c.file), []byte(c.content), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := c.h.OwnServers(env, mine); !slices.Equal(got, []string{"other"}) {
			t.Errorf("%T read %v from its own home, want other", c.h, got)
		}
	}
}
