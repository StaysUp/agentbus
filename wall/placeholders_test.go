package wall

import (
	"os"
	"path/filepath"
	"testing"
)

// put writes an empty file, and its folders, for each path under dir.
func put(t *testing.T, dir string, paths ...string) {
	t.Helper()
	for _, p := range paths {
		p = filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// A file or folder of the project's own is never taken for the wall's.
func TestPlaceholdersAreDevicesAlone(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, ".bashrc", ".vscode/settings.json", ".claude/agents/mine.md")
	if got := placeholders(dir); len(got) != 0 {
		t.Errorf("placeholders %q, want none", got)
	}
	empty := t.TempDir()
	if err := os.Mkdir(filepath.Join(empty, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := placeholders(empty); len(got) != 0 {
		t.Errorf("with an empty .claude of its own: placeholders %q, want none", got)
	}
}
