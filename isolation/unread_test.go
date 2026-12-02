package isolation

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// A file or a folder the copy still holds that could not be read is not
// gone, on every backend: a checkpoint fails rather than record its files
// as removed, which an apply would then carry out in the person's folder.
// Once it can be read again, the next checkpoint records the turn's work
// and the apply that follows removes nothing.
func TestUnreadableNeverRemoved(t *testing.T) {
	cases := []struct {
		name, lock string
		earlier    bool // the file is one an earlier turn made
	}{
		{"a file", "data/seed.sql", false},
		{"a folder", "data", false},
		{"a file an earlier turn made", "data/new.sql", true},
	}
	for _, backend := range []string{Git, Copy, Overlay} {
		for _, c := range cases {
			t.Run(backend+"/"+c.name, func(t *testing.T) {
				if backend == Overlay {
					if why := overlayWhy(t.TempDir()); why != "" {
						t.Skip(why)
					}
				}
				unreadNotRemoved(t, backend, c.lock, c.earlier)
			})
		}
	}
}

func unreadNotRemoved(t *testing.T, backend, lock string, earlier bool) {
	// The person's folder is a clone, so its files have the mode git gives
	// them under this umask, as the git backend's checkout does.
	seed, repo := t.TempDir(), filepath.Join(t.TempDir(), "repo")
	fixture(t, seed, map[string]string{"a.txt": "a0", "data/seed.sql": "insert\n"})
	for _, args := range [][]string{{"-C", seed, "init", "-q"}, {"-C", seed, "add", "-A"},
		{"-C", seed, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "c"}, {"clone", "-q", seed, repo}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	age(t, repo)
	b, s := open(t, backend, repo)
	if earlier {
		fixture(t, s.Dir, map[string]string{"data/new.sql": "made\n"})
		if _, err := b.Checkpoint(s, "t0"); err != nil {
			t.Fatal(err)
		}
	}
	// The turn edits a.txt and the file, and leaves data, or the file in it,
	// closed to the runner (a container that took the folder as its own).
	file := "data/seed.sql"
	if earlier {
		file = "data/new.sql"
	}
	fixture(t, s.Dir, map[string]string{"a.txt": "a1", file: "edited\n"})
	locked := filepath.Join(s.Dir, filepath.FromSlash(lock))
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	unlock := func() {
		os.Chmod(locked, 0o755)
		if lock != "data" {
			os.Chmod(locked, 0o644)
		}
	}
	defer unlock()
	var c Checkpoint
	var err error
	asReader(t, func() {
		if f, err := os.Open(filepath.Join(s.Dir, filepath.FromSlash(file))); err == nil {
			f.Close()
			t.Skip("this process reads every file")
		}
		c, err = b.Checkpoint(s, "t1")
	})
	if err == nil {
		unlock()
		if cs := changeset(t, s, c.Name); cs[file] {
			if _, aerr := applyIn(t, s, repo, Base, c.Name); aerr == nil {
				if _, serr := os.Stat(filepath.Join(repo, filepath.FromSlash(file))); serr != nil && !earlier {
					t.Errorf("an apply removed %s from the person's folder: %v", file, serr)
				}
			}
		}
		t.Fatalf("a checkpoint over what could not be read: %+v, want an error", c)
	}
	// A copy with a private git fails in git, which reads every file.
	if !s.hasShadow() && !errors.Is(err, errNotRead) {
		t.Fatalf("checkpoint: %v, want %v", err, errNotRead)
	}
	unlock()
	c, err = b.Checkpoint(s, "t2")
	if err != nil {
		t.Fatal(err)
	}
	if cs := changeset(t, s, c.Name); !cs["a.txt"] || !cs[file] {
		t.Fatalf("changeset after it could be read again: %v, want a.txt and %s", cs, file)
	}
	if _, err := applyIn(t, s, repo, Base, c.Name); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(repo, filepath.FromSlash(file))); got != "edited\n" {
		t.Fatalf("%s in the person's folder after the apply: %q, want the turn's edit", file, got)
	}
}

// A checkpoint whose walk was truncated may leave out a file under a folder
// that could not be read. The next checkpoint, not truncated, must not take
// that file as removed either: an apply from the Base would remove it from
// the person's folder. The truncated walk is made by hand, as reaching
// workspace.MaxSnapshotFiles takes 200,000 files.
func TestUnreadableAfterTruncatedNotRemoved(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	repo := t.TempDir()
	fixture(t, repo, map[string]string{"a.txt": "a0", "data/seed.sql": "insert\n"})
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "c"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	b, s := open(t, Git, repo)
	if s.hasShadow() {
		t.Skip("the git backend now keeps a private git")
	}
	fixture(t, s.Dir, map[string]string{"a.txt": "a1"})
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	// t1 as a truncated walk over a locked data would record it: without
	// data/seed.sql.
	list, err := headers(s)
	if err != nil {
		t.Fatal(err)
	}
	h := list[len(list)-1]
	tr := s.trees()
	ed := tr.edit(h.Tree.Root, -1)
	if err := ed.remove("data/seed.sql"); err != nil {
		t.Fatal(err)
	}
	h.Tree.Root, _ = ed.finish()
	h.Tree.Truncated = true
	if err := tr.flush(); err != nil {
		t.Fatal(err)
	}
	hb, _ := json.Marshal(h)
	if err := os.WriteFile(filepath.Join(s.checkpointDir(), h.file+".json"), hb, 0o600); err != nil {
		t.Fatal(err)
	}
	// The next turn edits a.txt; data is still locked, and the copy is back
	// under the limit.
	fixture(t, s.Dir, map[string]string{"a.txt": "a2"})
	locked := filepath.Join(s.Dir, "data")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(locked, 0o755)
	c, err := b.Checkpoint(s, "t2")
	os.Chmod(locked, 0o755)
	if err == nil {
		if changeset(t, s, c.Name)["data/seed.sql"] {
			t.Fatal("a file the copy still holds was recorded as removed from the Base")
		}
		t.Fatalf("a checkpoint over what could not be read: %+v, want an error", c)
	}
	if !errors.Is(err, errNotRead) {
		t.Fatalf("checkpoint: %v, want %v", err, errNotRead)
	}
}

// A folder made again after a checkpoint recorded it removed, then closed to
// the runner, is not known to be empty. The next checkpoint must fail: taken
// as it was listed, it lacks the folder's new file, as the last one did, and
// an apply from the Base removes the person's file while the copy holds the
// turn's. Each backend is opened from the folder and, where it can be, from
// a snapshot of it (a remote runner's copy, with no private git).
func TestUnlistedFolderMadeAgainNotRemoved(t *testing.T) {
	for _, backend := range []string{Git, Copy, Overlay} {
		for _, fromSnapshot := range []bool{false, true} {
			if backend == Git && fromSnapshot {
				continue // a worktree is made from the repository only
			}
			name := backend + "/from the folder"
			if fromSnapshot {
				name = backend + "/from a snapshot"
			}
			t.Run(name, func(t *testing.T) {
				if backend == Overlay {
					if why := overlayWhy(t.TempDir()); why != "" {
						t.Skip(why)
					}
				}
				unlistedMadeAgain(t, backend, fromSnapshot)
			})
		}
	}
}

func unlistedMadeAgain(t *testing.T, backend string, fromSnapshot bool) {
	seed, repo := t.TempDir(), filepath.Join(t.TempDir(), "repo")
	fixture(t, seed, map[string]string{"a.txt": "a0", "data/seed.sql": "insert\n"})
	for _, args := range [][]string{{"-C", seed, "init", "-q"}, {"-C", seed, "add", "-A"},
		{"-C", seed, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "c"}, {"clone", "-q", seed, repo}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	age(t, repo)
	var b Backend
	var s *Space
	if fromSnapshot {
		b, s = openFromSnapshotOn(t, backend, repo)
	} else {
		b, s = open(t, backend, repo)
	}
	data := filepath.Join(s.Dir, "data")
	if err := os.RemoveAll(data); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	fixture(t, s.Dir, map[string]string{"a.txt": "a1", "data/seed.sql": "made again\n"})
	if err := os.Chmod(data, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(data, 0o755)
	var c Checkpoint
	var err error
	asReader(t, func() {
		if _, err := os.ReadDir(data); err == nil {
			t.Skip("this process lists every folder")
		}
		c, err = b.Checkpoint(s, "t2")
	})
	os.Chmod(data, 0o755)
	if err == nil {
		if _, aerr := applyIn(t, s, repo, Base, c.Name); aerr == nil {
			if _, serr := os.Stat(filepath.Join(repo, "data", "seed.sql")); serr != nil {
				t.Errorf("an apply removed data/seed.sql from the person's folder, while the copy holds %q", read(t, filepath.Join(s.Dir, "data", "seed.sql")))
			}
		}
		t.Fatalf("a checkpoint over a folder that could not be listed: %+v, want an error", c)
	}
	if !s.hasShadow() && !errors.Is(err, errNotRead) {
		t.Fatalf("checkpoint: %v, want %v", err, errNotRead)
	}
	// Once it can be listed, the turn's file is recorded and applied.
	c, err = b.Checkpoint(s, "t3")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := applyIn(t, s, repo, Base, c.Name); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(repo, "data", "seed.sql")); got != "made again\n" {
		t.Fatalf("data/seed.sql in the person's folder after the apply: %q, want the turn's", got)
	}
}
