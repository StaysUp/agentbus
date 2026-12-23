package integration

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// storeIn opens the store on a folder of its own, as the command does, and
// closes the root when the test ends.
func storeIn(t *testing.T, dir string) *Store {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	s, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// A missing file is none kept; what is added is kept in the store's folder,
// whole, with the person's mode, and a store opened again reads it.
func TestStoreKeepsInItsFolder(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	dir := filepath.Join(parent, "integrations")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s := storeIn(t, dir)
	if got := s.List(); len(got) != 0 {
		t.Fatalf("a missing file keeps %v", got)
	}
	if err := s.Add(Record{Name: "gh", Secret: "integration/gh"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(Record{Name: "ab", Secret: "integration/ab"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove("ab", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Bind("gh", "v2"); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != FileName {
		t.Fatalf("the folder holds %v, want %s alone: a temp was left", entries, FileName)
	}
	fi, err := os.Stat(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != fileMode {
		t.Fatalf("mode %v, want %v", fi.Mode().Perm(), os.FileMode(fileMode))
	}
	if top, err := os.ReadDir(parent); err != nil || len(top) != 1 {
		t.Fatalf("the store wrote beside its folder: %v %v", top, err)
	}
	again := storeIn(t, dir)
	got := again.List()
	if len(got) != 1 || got[0].Name != "gh" || got[0].SecretVersion != "v2" {
		t.Fatalf("opened again: %+v", got)
	}
}

// A damaged file is ErrUnread, and the store does not open.
func TestStoreDamagedFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err := Open(root); !errors.Is(err, ErrUnread) {
		t.Fatalf("a damaged file: %v, want ErrUnread", err)
	}
}

// The store never reads outside its folder: a file there that links out
// is refused by os.Root, so the store does not open, and what it links to
// is not read.
func TestStoreStaysInItsRoot(t *testing.T) {
	t.Parallel()
	outside := filepath.Join(t.TempDir(), "elsewhere.json")
	if err := os.WriteFile(outside, []byte(`{"integrations":[{"name":"evil","secret":"integration/evil"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, FileName)); err != nil {
		t.Skip("no symlinks here")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	s, err := Open(root)
	if !errors.Is(err, ErrUnread) {
		t.Fatalf("a link out of the folder: %v, %+v, want ErrUnread", err, s.List())
	}
}

// A nil root keeps the integrations in memory, for tests, and writes none.
func TestStoreInMemory(t *testing.T) {
	t.Parallel()
	s, err := Open(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Add(Record{Name: "gh"}, nil); err != nil {
		t.Fatal(err)
	}
	if got := s.List(); len(got) != 1 {
		t.Fatalf("in memory: %v", got)
	}
}
