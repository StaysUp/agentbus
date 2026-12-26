package runner

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
)

// ListHome lists the usual config paths a home holds, with sizes, and never
// a vendor sign-in: not by its name, not inside a folder, not through a
// link. A path of the wrong kind is left out.
func TestListHome(t *testing.T) {
	home := t.TempDir()
	for p, c := range map[string]string{
		".claude/settings.json": "{}", ".claude/agents/a.md": "12345", ".claude/agents/deep/b.md": "1",
		".claude/.credentials.json": "x", ".codex/auth.json": "x", ".gemini/antigravity-cli/antigravity-oauth-token": "x",
		".config/gh/hosts.yml": "abcd",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(home, p)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, p), []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// ~/.gitconfig is a link to codex's sign-in; ~/.ssh/config is a folder.
	if err := os.Symlink(filepath.Join(home, ".codex", "auth.json"), filepath.Join(home, ".gitconfig")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".ssh", "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	paths := append(slices.Clone(settings.UsualHomeFiles), "~/.claude/.credentials.json", "~/.codex/auth.json", "~/.codex/")
	got := ListHome(home, paths)
	want := []queue.HomeFile{
		{Path: "~/.claude/settings.json", Kind: "file", Size: 2},
		{Path: "~/.claude/agents/", Kind: "folder", Size: 6, Files: 2},
		{Path: "~/.codex/", Kind: "folder", Size: 0, Files: 0},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("ListHome:\n%+v\nwant\n%+v", got, want)
	}
}

// OpenCode's login and database are refused wherever its data folder is:
// named, or inside a granted folder, the default ~/.local/share or a moved
// XDG_DATA_HOME. The rest of the folder goes.
func TestListHomeLeavesOpenCodeSignInOut(t *testing.T) {
	home := t.TempDir()
	for p, c := range map[string]string{
		".local/share/opencode/auth.json": "x", ".local/share/opencode/opencode.db": "xy",
		".local/share/opencode/log/run.log": "abc",
		"xdg/opencode/auth.json":            "x", "xdg/opencode/opencode.db": "x",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(home, p)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, p), []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := ListHome(home, []string{"~/.local/share/opencode/auth.json", "~/.local/share/opencode/opencode.db",
		"~/.local/share/opencode/", "~/xdg/"})
	want := []queue.HomeFile{
		{Path: "~/.local/share/opencode/", Kind: "folder", Size: 3, Files: 1},
		{Path: "~/xdg/", Kind: "folder", Size: 0, Files: 0},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("ListHome:\n%+v\nwant\n%+v", got, want)
	}
}
