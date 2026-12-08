package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/metrics"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/staysup/agentbus/testwait"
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

func TestListBoundsGoroutineCreation(t *testing.T) {
	root := t.TempDir()
	workers := max(4, runtime.GOMAXPROCS(0))
	count := max(512, 2*workers+128)
	for i := range count {
		if err := os.Mkdir(filepath.Join(root, fmt.Sprint(i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	samples := []metrics.Sample{{Name: "/sched/goroutines-created:goroutines"}}
	runtime.GC() // Start the runtime's GC workers before counting.
	metrics.Read(samples)
	before := samples[0].Value.Uint64()
	list, truncated, err := List(root, true, 0, nil)
	metrics.Read(samples)
	created := samples[0].Value.Uint64() - before
	if err != nil || truncated || len(list) != count {
		t.Fatalf("listed %d of %d directories, truncated=%t, err=%v", len(list), count, truncated, err)
	}
	// The metric is process-wide. Allow runtime and test goroutines as well as the workers.
	if created > uint64(workers+64) {
		t.Fatalf("listing %d directories created %d goroutines with a worker limit of %d", count, created, workers)
	}
}

func TestListRejectsReplacedDirectory(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "docs")
	write(t, filepath.Join(path, "old.txt"), "old")
	listed, truncated, err := list(root, true, 10, nil, func(dir *os.Root, name string) (fs.FileInfo, error) {
		info, err := dir.Lstat(name)
		if err == nil && dir.Name() == root && name == "docs" {
			if err := os.Rename(path, filepath.Join(root, "old-docs")); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(path, "new.txt"), "new")
		}
		return info, err
	})
	var unlisted *NotListed
	if truncated || !errors.As(err, &unlisted) || !reflect.DeepEqual(unlisted.Folders, []string{"docs"}) {
		t.Fatalf("truncated=%t, err=%v, want only docs unlisted", truncated, err)
	}
	if got := rels(listed); !reflect.DeepEqual(got, map[string]bool{"docs": true}) {
		t.Fatalf("listed %v, want only docs", got)
	}
}

func TestListFileLimit(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a", "b", "c"} {
		write(t, filepath.Join(root, name, "file"), "data")
	}
	if err := os.Symlink(root, filepath.Join(root, "cycle")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		limit, files int
		truncated    bool
	}{
		{5, 4, false},
		{4, 4, false},
		{3, 3, true},
		{2, 2, true},
		{0, 0, true},
	} {
		t.Run(fmt.Sprint(tc.limit), func(t *testing.T) {
			list, truncated, err := List(root, true, tc.limit, nil)
			files := 0
			for _, entry := range list {
				if !entry.Info.IsDir() {
					files++
				}
			}
			if err != nil || truncated != tc.truncated || files != tc.files {
				t.Fatalf("got %d files, truncated=%t, err=%v, want %d files, truncated=%t",
					files, truncated, err, tc.files, tc.truncated)
			}
		})
	}
}

// Each worker reaches its share of the budget before any can try for more.
func TestListSharesFileBudget(t *testing.T) {
	const dirs = 4
	const limit = 100
	root := t.TempDir()
	counts := make(map[string]*atomic.Int64, dirs)
	for i := range dirs {
		dir := filepath.Join(root, fmt.Sprint(i))
		counts[dir] = new(atomic.Int64)
		for j := range limit + 1 {
			write(t, filepath.Join(dir, fmt.Sprint(j)), "")
		}
	}
	start := make(chan struct{})
	var ready, stats atomic.Int64
	stat := func(dir *os.Root, name string) (fs.FileInfo, error) {
		if count := counts[dir.Name()]; count != nil {
			stats.Add(1)
			if count.Add(1) == limit/dirs+1 {
				if ready.Add(1) == dirs {
					close(start)
				}
				testwait.Recv(t, "workers reaching the shared file limit", start)
			}
		}
		return dir.Lstat(name)
	}
	out, truncated, err := list(root, true, limit, nil, stat)
	if err != nil || !truncated || len(out) != limit+dirs {
		t.Fatalf("listed %d entries, truncated=%t, err=%v", len(out), truncated, err)
	}
	if got := stats.Load(); got > limit+dirs {
		t.Fatalf("looked up %d files, want at most %d with one shared limit", got, limit+dirs)
	}
}

func TestListRefundsUnreadableDirectory(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"good", "bad"} {
		for _, file := range []string{"first", "second"} {
			write(t, filepath.Join(root, dir, file), "")
		}
	}
	bad := filepath.Join(root, "bad")
	good := filepath.Join(root, "good")
	synctest.Test(t, func(t *testing.T) {
		badReserved := make(chan struct{})
		refund := make(chan struct{})
		var badStats, goodStats int
		stat := func(dir *os.Root, name string) (fs.FileInfo, error) {
			switch dir.Name() {
			case bad:
				badStats++
				if badStats == 2 {
					close(badReserved)
					testwait.Recv(t, "permission to return the unreadable folder error", refund)
					return nil, fs.ErrPermission
				}
			case good:
				goodStats++
				if goodStats == 2 {
					testwait.Recv(t, "unreadable folder reserving its first file", badReserved)
				}
			}
			return dir.Lstat(name)
		}

		var out []Entry
		var truncated bool
		var err error
		done := make(chan struct{})
		go func() {
			out, truncated, err = list(root, true, 2, nil, stat)
			close(done)
		}()

		// Hold the unreadable folder's reservation until the readable folder
		// has hit the limit and reported its partial result.
		synctest.Wait()
		close(refund)
		testwait.Recv(t, "workspace listing", done)

		if goodStats != 4 {
			t.Errorf("looked up %d files in good, want 2 on each of two reads", goodStats)
		}
		var unlisted *NotListed
		if truncated || !errors.As(err, &unlisted) || !reflect.DeepEqual(unlisted.Folders, []string{"bad"}) {
			t.Fatalf("truncated=%t, err=%v, want only bad unlisted", truncated, err)
		}
		want := map[string]bool{"good": true, "bad": true, "good/first": true, "good/second": true}
		if got := rels(out); !reflect.DeepEqual(got, want) {
			t.Fatalf("listed %v, want %v", got, want)
		}
	})
}
