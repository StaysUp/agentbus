package folders

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestCheckName(t *testing.T) {
	for _, bad := range []string{"", ".", "..", "a/b", "/", "a\x00b", string(make([]byte, MaxName+1))} {
		if !errors.Is(CheckName(bad), ErrBadName) {
			t.Errorf("CheckName(%q) took it", bad)
		}
	}
	for _, good := range []string{"a", ".hidden", "my project", "..a", string(slices.Repeat([]byte("x"), MaxName))} {
		if err := CheckName(good); err != nil {
			t.Errorf("CheckName(%q): %v", good, err)
		}
	}
}

// List names folders only, hidden ones and links to folders included, and
// never a file or a link to one.
func TestListNamesFoldersOnly(t *testing.T) {
	home := t.TempDir()
	for _, d := range []string{"b", "a", ".hidden", "a/inner"} {
		if err := os.Mkdir(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, "file"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	os.Symlink(filepath.Join(home, "a"), filepath.Join(home, "to-a"))
	os.Symlink(filepath.Join(home, "file"), filepath.Join(home, "to-file"))
	os.Symlink(filepath.Join(home, "nowhere"), filepath.Join(home, "broken"))

	l, err := List("~", home, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if l.Path != home || l.Parent != filepath.Dir(home) || l.More || !slices.Equal(l.Folders, []string{".hidden", "a", "b", "to-a"}) {
		t.Fatalf("List(~): %+v", l)
	}
	// Cleaned, and its parent one up.
	if l, err = List(home+"/a/../a/", home, 0, 0); err != nil || l.Path != filepath.Join(home, "a") || l.Parent != home || !slices.Equal(l.Folders, []string{"inner"}) {
		t.Fatalf("List(a): %+v %v", l, err)
	}
	// An empty folder lists as empty, not nil.
	if l, err = List(filepath.Join(home, "b"), home, 0, 0); err != nil || l.Folders == nil || len(l.Folders) != 0 {
		t.Fatalf("List(b): %+v %v", l, err)
	}
	// At most max, and More says the rest were left out.
	if l, err = List(home, home, 2, 0); err != nil || !l.More || !slices.Equal(l.Folders, []string{".hidden", "a"}) {
		t.Fatalf("List with max 2: %+v %v", l, err)
	}
	// At most maxBytes of JSON strings, each with its quotes and a comma:
	// ".hidden" takes 10 bytes, "a" 4 more.
	if l, err = List(home, home, 0, 14); err != nil || !l.More || !slices.Equal(l.Folders, []string{".hidden", "a"}) {
		t.Fatalf("List with 14 bytes: %+v %v", l, err)
	}
	if l, err = List(home, home, 0, 13); err != nil || !l.More || !slices.Equal(l.Folders, []string{".hidden"}) {
		t.Fatalf("List with 13 bytes: %+v %v", l, err)
	}
	// The root has no parent.
	if l, err = List("/", home, 0, 0); err != nil || l.Path != "/" || l.Parent != "" {
		t.Fatalf("List(/): %+v %v", l, err)
	}
	for path, want := range map[string]error{
		filepath.Join(home, "file"):    ErrNotDir,
		filepath.Join(home, "missing"): ErrNoFolder,
		"relative":                     ErrNotAbsolute,
	} {
		if _, err := List(path, home, 0, 0); !errors.Is(err, want) {
			t.Errorf("List(%s): %v, want %v", path, err, want)
		}
	}
	if _, err := List("~", "", 0, 0); !errors.Is(err, ErrNoHome) {
		t.Errorf("List(~) with no home: %v", err)
	}
}

// Make makes one folder in a parent that is there, and never reuses one.
func TestMakeOneFolder(t *testing.T) {
	home := t.TempDir()
	made, err := Make("~", "fresh", home)
	if err != nil || made != filepath.Join(home, "fresh") {
		t.Fatalf("Make: %q %v", made, err)
	}
	if fi, err := os.Stat(made); err != nil || !fi.IsDir() || fi.Mode().Perm()&0o700 != 0o700 {
		t.Fatalf("the made folder: %v %v", fi, err)
	}
	if _, err := Make(home, "fresh", home); !errors.Is(err, ErrExists) {
		t.Errorf("Make of an existing folder: %v", err)
	}
	os.WriteFile(filepath.Join(home, "file"), nil, 0o644)
	if _, err := Make(home, "file", home); !errors.Is(err, ErrExists) {
		t.Errorf("Make over a file: %v", err)
	}
	if _, err := Make(filepath.Join(home, "missing"), "x", home); !errors.Is(err, ErrNoFolder) {
		t.Errorf("Make in a missing parent: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "missing")); !os.IsNotExist(err) {
		t.Errorf("the missing parent was made: %v", err)
	}
	if _, err := Make(filepath.Join(home, "file"), "x", home); !errors.Is(err, ErrNotDir) {
		t.Errorf("Make in a file: %v", err)
	}
	for _, bad := range []string{"", "..", "a/b"} {
		if _, err := Make(home, bad, home); !errors.Is(err, ErrBadName) {
			t.Errorf("Make(%q): %v", bad, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "a")); !os.IsNotExist(err) {
		t.Errorf("a/b made a: %v", err)
	}
}
