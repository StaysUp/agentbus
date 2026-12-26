package runner

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	got, err := ListHome(home, paths)
	if err != nil {
		t.Fatal(err)
	}
	want := []queue.HomeFile{
		{Path: "~/.claude/settings.json", Kind: "file", Size: 2},
		{Path: "~/.claude/agents/", Kind: "folder", Size: 6, Files: 2},
		{Path: "~/.codex/", Kind: "folder", Size: 0, Files: 0},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("ListHome:\n%+v\nwant\n%+v", got, want)
	}
}

// A hard link to a vendor sign-in, or to ~/.claude.json, inside a usual
// folder, is neither counted nor listed, as home_files leaves it out.
// ~/.claude.json itself is still offered, for its mcpServers.
func TestListHomeSignInByFile(t *testing.T) {
	home := t.TempDir()
	for p, c := range map[string]string{".codex/auth.json": "secret-shaped", ".claude.json": "{}", ".claude/agents/a.md": "12345"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(home, p)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, p), []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(filepath.Join(home, ".codex", "auth.json"), filepath.Join(home, ".claude", "agents", "auth.md")); err != nil {
		t.Skipf("no hard links here: %v", err)
	}
	if err := os.Link(filepath.Join(home, ".claude.json"), filepath.Join(home, ".claude", "agents", "claude.md")); err != nil {
		t.Fatal(err)
	}
	got, err := ListHome(home, []string{"~/.claude.json", "~/.claude/agents/"})
	if err != nil {
		t.Fatal(err)
	}
	want := []queue.HomeFile{{Path: "~/.claude.json", Kind: "file", Size: 2, Part: "mcpServers"}, {Path: "~/.claude/agents/", Kind: "folder", Size: 5, Files: 1}}
	if !slices.Equal(got, want) {
		t.Fatalf("ListHome:\n%+v\nwant\n%+v", got, want)
	}
}

// A sign-in that cannot be looked up is said, never listed around: no copy
// would go either.
func TestListHomeSignInNotChecked(t *testing.T) {
	home := t.TempDir()
	codex := filepath.Join(home, ".codex")
	if err := os.Mkdir(codex, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(codex, 0o700) })
	if _, err := os.Stat(filepath.Join(codex, "auth.json")); os.IsNotExist(err) {
		t.Skip("this user can search every folder")
	}
	if got, err := ListHome(home, settings.UsualHomeFiles); err == nil || !strings.Contains(err.Error(), "codex's sign-in could not be checked") {
		t.Errorf("%+v %v, want an error naming codex's sign-in", got, err)
	}
}
