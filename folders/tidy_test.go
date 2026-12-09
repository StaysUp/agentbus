package folders

import (
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

// clock is a time a test moves by hand.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func openAt(t *testing.T, path string, c *clock) *Registry {
	t.Helper()
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	r.SetClock(c.now)
	return r
}

func listed(r *Registry) map[string]Folder {
	out := map[string]Folder{}
	for _, f := range r.List(100) {
		out[f.Ref] = f
	}
	return out
}

func inFile(t *testing.T, path, ref string) bool {
	t.Helper()
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	_, ok := r.Path(ref)
	return ok
}

// A folder no longer there is reported missing at once, and stays in the
// file and the wall's list for 7 days; past that it leaves both. Registered
// again, it gets the same reference. A folder there again before then is no
// longer missing.
func TestTidyMissingFolder(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)}
	file := filepath.Join(t.TempDir(), "folders.json")
	r := openAt(t, file, c)
	gone, back := filepath.Join(t.TempDir(), "gone"), filepath.Join(t.TempDir(), "back")
	for _, d := range []string{gone, back} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	ref, _ := r.Register(gone)
	backRef, _ := r.Register(back)
	if err := r.Tidy(); err != nil {
		t.Fatal(err)
	}
	if f := listed(r)[ref]; f.Missing {
		t.Fatal("a folder that is there reads missing")
	}
	for _, d := range []string{gone, back} {
		if err := os.Remove(d); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Tidy(); err != nil {
		t.Fatal(err)
	}
	if f, ok := listed(r)[ref]; !ok || !f.Missing {
		t.Fatalf("a missing folder is listed %v, missing %v", ok, f.Missing)
	}
	// Back again within the 7 days: no longer missing.
	if err := os.Mkdir(back, 0o700); err != nil {
		t.Fatal(err)
	}
	c.add(MissingFor - time.Minute)
	if err := r.Tidy(); err != nil {
		t.Fatal(err)
	}
	if !inFile(t, file, ref) || listed(r)[backRef].Missing {
		t.Fatalf("under 7 days: in the file %v; the folder back reads missing %v", inFile(t, file, ref), listed(r)[backRef].Missing)
	}
	if paths, err := r.Paths(); err != nil || !slices.Contains(paths, gone) {
		t.Fatalf("under 7 days missing, the wall's list %q %v lost it", paths, err)
	}
	c.add(time.Minute)
	if err := r.Tidy(); err != nil {
		t.Fatal(err)
	}
	if inFile(t, file, ref) {
		t.Fatal("7 days missing, the folder is still in the file")
	}
	if paths, _ := r.Paths(); slices.Contains(paths, gone) {
		t.Fatal("7 days missing, the folder is still on the wall's list")
	}
	if _, ok := listed(r)[backRef]; !ok || !inFile(t, file, backRef) {
		t.Fatal("the folder that came back was dropped")
	}
	// Registered again: the same reference, and not missing.
	if err := os.Mkdir(gone, 0o700); err != nil {
		t.Fatal(err)
	}
	again, err := r.Add(gone)
	if err != nil || again != ref {
		t.Fatalf("registered again: %q %v, want %q", again, err, ref)
	}
	if f := listed(r)[ref]; f.Missing {
		t.Fatal("registered again, it still reads missing")
	}
}

// A folder that cannot be read is not missing: only a path not there is.
// (Root reads it, and it stays all the same.)
func TestTidyUnreadableIsNotMissing(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)}
	r := openAt(t, filepath.Join(t.TempDir(), "folders.json"), c)
	parent := t.TempDir()
	dir := filepath.Join(parent, "in")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ref, _ := r.Register(dir)
	if err := os.Chmod(parent, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(parent, 0o700) })
	c.add(MissingFor + time.Hour)
	for range 2 {
		if err := r.Tidy(); err != nil {
			t.Fatal(err)
		}
		c.add(MissingFor)
	}
	if _, ok := r.Path(ref); !ok {
		t.Fatal("a folder that could not be read was removed")
	}
}

// A folder not used for 30 days leaves the list but stays in the file, so
// the wall still protects it. One a job uses (Use) stays listed past 30 days
// from its registration.
func TestIdleFolderLeavesListOnly(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)}
	file := filepath.Join(t.TempDir(), "folders.json")
	r := openAt(t, file, c)
	idle, used := t.TempDir(), t.TempDir()
	idleRef, _ := r.Register(idle)
	usedRef, _ := r.Register(used)
	c.add(IdleAfter - time.Hour)
	if l := listed(r); len(l) != 2 {
		t.Fatalf("under 30 days: %v, want both listed", l)
	}
	if err := r.Use(usedRef); err != nil {
		t.Fatal(err)
	}
	c.add(time.Hour)
	if err := r.Tidy(); err != nil {
		t.Fatal(err)
	}
	l := listed(r)
	if _, ok := l[idleRef]; ok {
		t.Fatal("30 days unused, the folder is still listed")
	}
	if _, ok := l[usedRef]; !ok {
		t.Fatal("a folder used within 30 days left the list")
	}
	paths, err := r.Paths()
	if err != nil || !slices.Contains(paths, idle) {
		t.Fatalf("the idle folder left the wall's list: %q %v", paths, err)
	}
	if !inFile(t, file, idleRef) {
		t.Fatal("the idle folder left the file")
	}
	// Used again: listed again.
	if err := r.Use(idleRef); err != nil {
		t.Fatal(err)
	}
	if _, ok := listed(r)[idleRef]; !ok {
		t.Fatal("used again, the folder is not listed")
	}
}

// Use writes the time at most once a minute per folder, and a reference the
// machine does not hold is skipped.
func TestUseStampsUsed(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)}
	file := filepath.Join(t.TempDir(), "folders.json")
	r := openAt(t, file, c)
	ref, _ := r.Register(t.TempDir())
	c.add(time.Hour)
	if err := r.Use(ref, "fld_0000000000000000"); err != nil {
		t.Fatal(err)
	}
	if got := listed(r)[ref].Used; !got.Equal(c.now()) {
		t.Fatalf("used %v, want %v", got, c.now())
	}
	if _, ok := r.Path("fld_0000000000000000"); ok {
		t.Fatal("Use registered an unknown reference")
	}
	before, _ := os.Stat(file)
	c.add(30 * time.Second)
	if err := r.Use(ref); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(file)
	if !after.ModTime().Equal(before.ModTime()) || listed(r)[ref].Used.Equal(c.now()) {
		t.Fatal("a second use within a minute was written")
	}
	// Read back by another process.
	r2 := openAt(t, file, c)
	if got := listed(r2)[ref].Used; got.IsZero() || !got.Before(c.now()) {
		t.Fatalf("the file holds used %v", got)
	}
}

// A folder one process removed stays removed: the other process's next
// write does not put it back from what it held.
func TestRemovalHoldsAcrossProcesses(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)}
	file := filepath.Join(t.TempDir(), "folders.json")
	a, b := openAt(t, file, c), openAt(t, file, c)
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o700); err != nil {
		t.Fatal(err)
	}
	ref, _ := a.Register(gone)
	if _, ok := b.Path(ref); !ok {
		t.Fatal("the other process does not see the folder")
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if err := a.Tidy(); err != nil {
		t.Fatal(err)
	}
	c.add(MissingFor)
	if err := a.Tidy(); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Register(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if inFile(t, file, ref) {
		t.Fatal("the other process's write put the removed folder back")
	}
	if paths, _ := b.Paths(); slices.Contains(paths, gone) {
		t.Fatal("the other process still walls the removed folder")
	}
}

// A folder replaced by a file is missing, and leaves the file and the wall's
// list after 7 days as a folder not there does (Codex review, 2026-12-07).
func TestTidyFileInPlaceIsMissing(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)}
	file := filepath.Join(t.TempDir(), "folders.json")
	r := openAt(t, file, c)
	dir := filepath.Join(t.TempDir(), "app")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ref, _ := r.Register(dir)
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("a file now"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.Tidy(); err != nil {
		t.Fatal(err)
	}
	if f, ok := listed(r)[ref]; !ok || !f.Missing {
		t.Fatalf("a file in the folder's place: listed %v, missing %v", ok, f.Missing)
	}
	c.add(MissingFor)
	if err := r.Tidy(); err != nil {
		t.Fatal(err)
	}
	if inFile(t, file, ref) {
		t.Fatal("7 days a file, the folder is still in the file")
	}
}
