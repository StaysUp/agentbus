package wall

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

// What a wall made is a read-only mount with nothing in it. A file or folder
// of the project's own is never taken for one, though the wall mounts
// .vscode and the like read-only on themselves.
func TestMadeByAWall(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "my project")
	put(t, dir, ".bashrc", ".mcp.json", ".profile", ".zshrc", "sub/.idea", ".vscode/settings.json")
	for _, name := range []string{".bashrc", ".profile", ".zshrc", "sub/.idea"} {
		if err := os.Chmod(filepath.Join(dir, name), 0o444); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitconfig"), []byte("[user]\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".claude", "out"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	at := strings.ReplaceAll(dir, " ", `\040`)
	var mounts strings.Builder
	for _, m := range [][2]string{
		{"", "rw"}, {"-other/.bashrc", "ro"}, {"/gone", "ro"},
		{"/.bashrc", "ro"}, {"/.claude", "ro"}, {"/sub/.idea", "ro"}, // a wall's
		{"/.mcp.json", "ro"}, {"/.gitconfig", "ro"}, {"/.vscode", "ro"}, // the project's: one may write it, two with something in them
		{"/.profile", "rw"}, {"/out", "ro"}, {"/out", "rw"}, // the turn can write there
	} {
		fmt.Fprintf(&mounts, "95 91 0:40 /x %s%s %s,nosuid,nodev - tmpfs tmpfs rw\n", at, m[0], m[1])
	}
	want := []string{".bashrc", ".claude", "sub/.idea"} // .zshrc is no mount
	if got := madeByAWall(dir, mounts.String()); !slices.Equal(got, want) {
		t.Errorf("made by a wall: %q, want %q", got, want)
	}
}
