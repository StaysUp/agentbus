package isolation

import (
	"os"
	"path/filepath"
	"testing"
)

// A copy we cannot preserve is never reset, even when git could remove the
// unreadable file without reading its contents.
func TestDiscardRefusesUnreadableOriginal(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read mode-000 files")
	}
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "base\n"})
	b, s := open(t, Copy, src)
	fixture(t, s.Dir, map[string]string{"a.txt": "unapplied\n", "b.txt": "only copy\n\x00original bytes\n"})
	path := filepath.Join(s.Dir, "b.txt")
	before := stateUnder(t, s.state())
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	if err := b.RestoreTo(s, Base); err == nil {
		t.Fatal("Discard ran without preserving the unreadable original")
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if read(t, path) != "only copy\n\x00original bytes\n" || read(t, filepath.Join(s.Dir, "a.txt")) != "unapplied\n" {
		t.Fatal("refused preparation changed the working files")
	}
	sameTree(t, "refused preparation metadata", s.state(), before)
	if err := b.RestoreTo(s, Base); err != nil {
		t.Fatal(err)
	}
	if read(t, path) != "<missing>" || read(t, filepath.Join(s.Dir, "a.txt")) != "base\n" {
		t.Fatal("retry did not discard the edits")
	}
}
