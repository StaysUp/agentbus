//go:build linux || darwin

package isolation

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestDiscardRefusesSpecialEntry(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "base\n"})
	b, s := open(t, Copy, src)
	fixture(t, s.Dir, map[string]string{"b.txt": "only copy\n\x00original bytes\n"})
	path := filepath.Join(s.Dir, "tool.pipe")
	if err := unix.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	before := stateUnder(t, s.state())
	if err := b.RestoreTo(s, Base); !errors.Is(err, ErrDiscardEntry) {
		t.Fatalf("Discard did not explain the blocking entry: %v", err)
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeNamedPipe == 0 ||
		read(t, filepath.Join(s.Dir, "b.txt")) != "only copy\n\x00original bytes\n" {
		t.Fatalf("refused Discard changed the originals: %v", err)
	}
	sameTree(t, "refused preparation metadata", s.state(), before)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := b.RestoreTo(s, Base); err != nil {
		t.Fatalf("retry after removing the special entry: %v", err)
	}
	if read(t, filepath.Join(s.Dir, "b.txt")) != "<missing>" {
		t.Fatal("retry did not discard the edit")
	}
}
