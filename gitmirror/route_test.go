package gitmirror

import (
	"os"
	"path/filepath"
	"testing"
)

// Only git's smart HTTP on a repository of two plain parts is served.
func TestRouteOf(t *testing.T) {
	for _, c := range []struct {
		method, path, query string
		want                Route
		ok                  bool
	}{
		{"GET", "o/r.git/info/refs", "service=git-upload-pack", Route{Repo: "o/r.git", Advertise: true}, true},
		{"GET", "o/r.git/info/refs", "service=git-receive-pack", Route{Repo: "o/r.git", Advertise: true, Push: true}, true},
		{"POST", "o/r.git/git-upload-pack", "", Route{Repo: "o/r.git"}, true},
		{"POST", "o/r.git/git-receive-pack", "", Route{Repo: "o/r.git", Push: true}, true},
		{"GET", "o/r.git/info/refs", "", Route{}, false},          // the dumb protocol
		{"GET", "o/r.git/objects/info/packs", "", Route{}, false}, // the dumb protocol
		{"GET", "o/r.git/git-upload-pack", "", Route{}, false},    // a POST
		{"POST", "o/r/git-upload-pack", "", Route{}, false},       // no .git
		{"POST", "../r.git/git-upload-pack", "", Route{}, false},  // out of the folder
		{"POST", "o/..git/git-upload-pack", "", Route{}, false},   // out of the folder
		{"POST", "o/a/r.git/git-upload-pack", "", Route{}, false}, // three parts
		{"POST", "o/.git/git-upload-pack", "", Route{}, false},    // no name
		{"GET", "o/r.git/info/refs", "service=git-upload-archive", Route{}, false},
	} {
		got, ok := RouteOf(c.method, c.path, c.query)
		if ok != c.ok || got != c.want {
			t.Errorf("%s %s?%s: %+v %v", c.method, c.path, c.query, got, ok)
		}
	}
	for _, k := range []string{"github/o/r.git", "a"} {
		if !keyOK(k) {
			t.Errorf("%s refused", k)
		}
	}
	for _, k := range []string{"", "/a", "a/../b", "a//b", "../a", "a/"} {
		if keyOK(k) {
			t.Errorf("%s taken", k)
		}
	}
}

// New removes what a stop cut short: a staging store, which may hold a
// push's objects that never landed, and forgotten mirrors; a mirror stays.
func TestNewClearsWhatAStopLeft(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{".staging/abc/objects", ".forgotten-1/o/r.git", "it/o/r.git"} {
		if err := os.MkdirAll(filepath.Join(dir, p), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err := New(root); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]bool{".staging": false, ".forgotten-1": false, "it/o/r.git": true} {
		if _, err := os.Stat(filepath.Join(dir, p)); (err == nil) != want {
			t.Errorf("%s: there %v, want %v", p, err == nil, want)
		}
	}
}
