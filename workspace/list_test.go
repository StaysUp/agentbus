package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/metrics"
	"strconv"
	"testing"
)

// A folder List cannot list is a *NotListed naming it, never a folder taken
// as empty: a checkpoint that took it so would record its files as removed.
// The rest is still listed, for a caller that only reads, and Walk and
// WalkParallel say the same. Once it can be listed, nothing is missing.
func TestListNamesAFolderItCannotList(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a.txt"), "a")
	write(t, filepath.Join(dir, "data", "seed.sql"), "s")
	write(t, filepath.Join(dir, "data", "more", "b.sql"), "b")
	locked := filepath.Join(dir, "data")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(locked, 0o755)
	if _, err := os.ReadDir(locked); err == nil {
		t.Skip("this process lists every folder")
	}
	unlisted := func(err error) []string {
		var nl *NotListed
		if !errors.As(err, &nl) || !errors.Is(err, ErrNotListed) {
			t.Fatalf("%v, want a NotListed", err)
		}
		return nl.Folders
	}
	list, _, err := List(dir, true, MaxSnapshotFiles, nil)
	if got := unlisted(err); !reflect.DeepEqual(got, []string{"data"}) {
		t.Fatalf("NotListed of %v, want data", got)
	}
	if got := rels(list); !got["a.txt"] || !got["data"] || len(got) != 2 {
		t.Fatalf("List: %v, want a.txt and data", got)
	}
	for name, walk := range map[string]func() (*Snapshot, error){
		"Walk":         func() (*Snapshot, error) { return Walk(dir, nil, nil) },
		"WalkParallel": func() (*Snapshot, error) { return WalkParallel(dir, nil, nil, 0) },
	} {
		snap, err := walk()
		unlisted(err)
		if _, ok := snap.File("a.txt"); !ok || snap.Len() != 1 {
			t.Fatalf("%s: %v, want a.txt alone", name, snap.Paths())
		}
	}
	// A folder whose names can be read but not looked at is not known
	// either: none of what it holds is listed.
	if err := os.Chmod(locked, 0o444); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(locked, "seed.sql")); err == nil {
		t.Skip("this process looks into every folder")
	}
	list, _, err = List(dir, true, MaxSnapshotFiles, nil)
	if got := unlisted(err); !reflect.DeepEqual(got, []string{"data"}) {
		t.Fatalf("NotListed of a folder it cannot search: %v, want data", got)
	}
	if got := rels(list); len(got) != 2 {
		t.Fatalf("List of a folder it cannot search: %v, want a.txt and data", got)
	}
	os.Chmod(locked, 0o755)
	list, _, err = List(dir, true, MaxSnapshotFiles, nil)
	if err != nil || !rels(list)["data/more/b.sql"] {
		t.Fatalf("List once it can be listed: %v %v", rels(list), err)
	}
}

// What leave holds is never listed, whether it can be or not, and nothing
// under it is: a folder, or a file at that path.
func TestListLeaves(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a.txt"), "a")
	write(t, filepath.Join(dir, "data", "pg", "x"), "x")
	write(t, filepath.Join(dir, "data", "keep"), "k")
	write(t, filepath.Join(dir, "b", "pg"), "a file where a folder was")
	locked := filepath.Join(dir, "data", "pg")
	os.Chmod(locked, 0)
	defer os.Chmod(locked, 0o755)
	list, _, err := List(dir, true, MaxSnapshotFiles, LeaveOf([]string{"data/pg", "b/pg"}))
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if got := rels(list); !reflect.DeepEqual(got, map[string]bool{"a.txt": true, "data": true, "data/keep": true, "b": true}) {
		t.Fatalf("List: %v", got)
	}
	snap, err := WalkLeave(dir, nil, nil, LeaveOf([]string{"data/pg", "b/pg"}))
	if err != nil || snap.Len() != 2 {
		t.Fatalf("WalkLeave: %v %v", snap.Paths(), err)
	}
}

// The root that cannot be listed is still its own error, with nothing
// listed.
func TestListRootIsItsOwnError(t *testing.T) {
	list, _, err := List(filepath.Join(t.TempDir(), "missing"), true, MaxSnapshotFiles, nil)
	if err == nil || errors.Is(err, ErrNotListed) || list != nil {
		t.Fatalf("List of a missing root: %v %v", list, err)
	}
}

func rels(list []Entry) map[string]bool {
	out := map[string]bool{}
	for _, e := range list {
		out[e.Rel] = true
	}
	return out
}

// List with skipGit leaves out every .git, at any depth and in any case,
// with all it holds.
func TestListSkipsDotGitAtEveryDepth(t *testing.T) {
	root := t.TempDir()
	for _, p := range []string{".git/HEAD", "lib/.git/hooks/x", "a/b/.GIT/config", "sub/.git", "lib/a.go", "lib/.github/y"} {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	list, _, err := List(root, true, 100, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range list {
		if InDotGit(e.Rel) {
			t.Errorf("listed %s", e.Rel)
		}
	}
	want := map[string]bool{"lib/a.go": false, "lib/.github/y": false}
	for _, e := range list {
		if _, ok := want[e.Rel]; ok {
			want[e.Rel] = true
		}
	}
	for p, ok := range want {
		if !ok {
			t.Errorf("did not list %s", p)
		}
	}
}

// List reads a tree with a fixed number of goroutines, never one per folder:
// on a tree of many empty folders, one per folder would hold thousands, each
// waiting its turn to read (#113).
func TestListStartsAFixedNumberOfGoroutines(t *testing.T) {
	root := t.TempDir()
	const folders = 1000
	for i := range folders {
		if err := os.Mkdir(filepath.Join(root, strconv.Itoa(i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// A collection starts a collector goroutine for each P that has none: on
	// its first cycle, and on the first after GOMAXPROCS rises (-cpu 1,64).
	runtime.GC()
	created := []metrics.Sample{{Name: "/sched/goroutines-created:goroutines"}}
	metrics.Read(created)
	before := created[0].Value.Uint64()
	list, truncated, err := List(root, true, MaxSnapshotFiles, nil)
	metrics.Read(created)
	if err != nil || truncated || len(list) != folders {
		t.Fatalf("List: %d of %d folders, truncated %v, %v", len(list), folders, truncated, err)
	}
	// The count is the whole process's: room for the runtime's own goroutines,
	// far below one per folder.
	if n, most := created[0].Value.Uint64()-before, uint64(listWorkers()+32); n > most {
		t.Fatalf("List of %d folders started %d goroutines, want at most %d", folders, n, most)
	}
}

// At limit files List lists them all; past them it says so. Folders do not
// count.
func TestListStopsPastTheLimit(t *testing.T) {
	root := t.TempDir()
	for _, p := range []string{"a/1", "a/2", "b/1", "b/2", "c/1"} {
		write(t, filepath.Join(root, filepath.FromSlash(p)), "x")
	}
	if list, truncated, err := List(root, true, 5, nil); err != nil || truncated || len(list) != 8 {
		t.Fatalf("List at the limit: %d entries, truncated %v, %v; want 8, not truncated", len(list), truncated, err)
	}
	if _, truncated, err := List(root, true, 4, nil); err != nil || !truncated {
		t.Fatalf("List past the limit: truncated %v, %v; want truncated", truncated, err)
	}
	// A worker stops at its first file past the limit: at limit 0, of a
	// root holding two files, List lists one.
	root = t.TempDir()
	write(t, filepath.Join(root, "1"), "x")
	write(t, filepath.Join(root, "2"), "x")
	if list, truncated, err := List(root, true, 0, nil); err != nil || !truncated || len(list) != 1 {
		t.Fatalf("List past the limit in one folder: %d entries, truncated %v, %v; want 1, truncated", len(list), truncated, err)
	}
	// Each worker stops at its first file past the limit and then takes
	// no more folders: at limit 0, of 2*listWorkers() folders of one file
	// each, List lists at most listWorkers() files.
	root = t.TempDir()
	for i := range 2 * listWorkers() {
		write(t, filepath.Join(root, strconv.Itoa(i), "f"), "x")
	}
	list, truncated, err := List(root, true, 0, nil)
	files := 0
	for _, e := range list {
		if !e.Info.IsDir() {
			files++
		}
	}
	if err != nil || !truncated || files > listWorkers() {
		t.Fatalf("List past the limit: %d files, truncated %v, %v; want at most %d", files, truncated, err, listWorkers())
	}
}
