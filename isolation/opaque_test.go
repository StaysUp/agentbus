package isolation

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

// A repo may hold a folder the person cannot list, such as a container's
// database (./data/postgres, uid 999, mode 700). What the Base could not see,
// AgentBus never touches: a copy opens, leaves the folder out of its Base and
// of every later checkpoint, whatever a turn puts there, and an apply writes
// the turn's other files and nothing in it. A copy made from the folder and
// one made from its snapshot agree.
func TestOpaqueFolderLeftAlone(t *testing.T) {
	cases := []struct {
		backend      string
		fromSnapshot bool
	}{
		{Git, false}, {Copy, false}, {Copy, true}, {Overlay, false}, {Overlay, true},
	}
	got := map[string][]string{}
	for _, c := range cases {
		name := c.backend + "/from the folder"
		if c.fromSnapshot {
			name = c.backend + "/from a snapshot"
		}
		t.Run(name, func(t *testing.T) {
			if c.backend == Overlay {
				if why := overlayWhy(t.TempDir()); why != "" {
					t.Skip(why)
				}
				if !c.fromSnapshot && os.Geteuid() == 0 {
					// The copy is made and mounted in one Open, and the
					// mount needs root's reads: root lists the folder.
					t.Skip("root lists every folder, and an overlay mount needs root's reads")
				}
			}
			got[name] = opaqueLeftAlone(t, c.backend, c.fromSnapshot)
		})
	}
	// The two ways of making a copy agree on what a turn changed.
	for _, b := range []string{Copy, Overlay} {
		a, s := got[b+"/from the folder"], got[b+"/from a snapshot"]
		if a != nil && s != nil && !reflect.DeepEqual(a, s) {
			t.Errorf("%s: from the folder %v, from a snapshot %v", b, a, s)
		}
	}
}

// opaqueLeftAlone answers the changeset of the turn, sorted.
func opaqueLeftAlone(t *testing.T, backend string, fromSnapshot bool) []string {
	seed, repo := t.TempDir(), filepath.Join(t.TempDir(), "repo")
	fixture(t, seed, map[string]string{"a.txt": "a0", "data/seed.sql": "insert\n"})
	for _, args := range [][]string{{"-C", seed, "init", "-q"}, {"-C", seed, "add", "-A"},
		{"-C", seed, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "c"}, {"clone", "-q", seed, repo}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	fixture(t, repo, map[string]string{"data/postgres/PG_VERSION": "16\n"})
	age(t, repo)
	locked := filepath.Join(repo, "data", "postgres")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(locked, 0o755)
	asReader(t, func() {
		if _, err := os.ReadDir(locked); err == nil {
			t.Skip("this process lists every folder")
		}
	})
	// The person's folder is read as a reader that cannot list past file
	// modes; an overlay is mounted after, as its mount needs root's reads.
	var b Backend
	var s *Space
	switch {
	case fromSnapshot:
		b, s = openFromSnapshotWith(t, backend, repo, func(take func()) { asReader(t, take) })
	case backend == Overlay:
		b, s = open(t, backend, repo) // not root: skipped above
	default:
		asReader(t, func() { b, s = open(t, backend, repo) })
	}
	if backend != Git {
		if !reflect.DeepEqual(s.Opaque, []string{"data/postgres"}) {
			t.Fatalf("opaque %v, want data/postgres", s.Opaque)
		}
		if _, err := os.Lstat(filepath.Join(s.Dir, "data", "postgres")); err == nil {
			t.Fatal("the copy holds the folder its Base could not list")
		}
	}
	// The turn edits a.txt and, on every backend that knows the folder,
	// writes where it is.
	fixture(t, s.Dir, map[string]string{"a.txt": "a1"})
	if backend != Git {
		fixture(t, s.Dir, map[string]string{"data/postgres/new.sql": "turn\n"})
	}
	c, err := b.Checkpoint(s, "t1")
	if err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	cs := changeset(t, s, c.Name)
	var names []string
	for p := range cs {
		names = append(names, p)
	}
	sort.Strings(names)
	if !reflect.DeepEqual(names, []string{"a.txt"}) {
		t.Fatalf("changeset %v, want a.txt alone", names)
	}
	if _, err := applyIn(t, s, repo, Base, c.Name); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if got := read(t, filepath.Join(repo, "a.txt")); got != "a1" {
		t.Fatalf("a.txt after the apply: %q", got)
	}
	os.Chmod(locked, 0o755)
	if got := read(t, filepath.Join(locked, "PG_VERSION")); got != "16\n" {
		t.Fatalf("PG_VERSION after the apply: %q", got)
	}
	if _, err := os.Lstat(filepath.Join(locked, "new.sql")); err == nil {
		t.Fatal("an apply wrote into the folder the Base could not list")
	}
	return names
}

// A folder whose names can be read but not searched is not a copy with its
// top left out: copyTree fails, as for a root it cannot read.
func TestCopyTreeFailsOverARootItCannotSearch(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "a"})
	if err := os.Chmod(src, 0o444); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(src, 0o755)
	if _, err := os.Lstat(filepath.Join(src, "a.txt")); err == nil {
		t.Skip("this process looks into every folder")
	}
	dst := filepath.Join(t.TempDir(), "copy")
	if _, opaque, err := copyTree(context.Background(), src, dst); err == nil {
		t.Fatalf("copyTree of a root it cannot search: opaque %v, no error", opaque)
	}
}

// A fork's Base is a checkpoint of its source, which may hold files in a
// folder the source's turn has since locked. The fork must not take that
// folder as opaque: its later checkpoints would leave out files its Base
// holds, and an apply would remove them from the person's folder (review,
// 2026-12-01, P1). A fork whose clone cannot list a folder the source saw is
// refused in plain words; once the folder can be listed, it is made, and its
// apply removes nothing.
func TestForkOverALockedFolderRemovesNothing(t *testing.T) {
	for _, fromSnapshot := range []bool{false, true} {
		name := "a copy with a private git"
		if fromSnapshot {
			name = "a copy from a snapshot"
		}
		t.Run(name, func(t *testing.T) {
			repo := t.TempDir()
			fixture(t, repo, map[string]string{"a.txt": "a0", "data/seed.sql": "insert\n"})
			age(t, repo)
			var b Backend
			var src *Space
			if fromSnapshot {
				b, src = openFromSnapshotOn(t, Copy, repo)
			} else {
				b, src = open(t, Copy, repo)
			}
			locked := filepath.Join(src.Dir, "data")
			if err := os.Chmod(locked, 0); err != nil {
				t.Fatal(err)
			}
			defer os.Chmod(locked, 0o755)
			if _, err := os.ReadDir(locked); err == nil {
				t.Skip("this process lists every folder")
			}
			req := Request{ID: "job_2", Workdir: src.Workdir, From: src, FromCheckpoint: Base}
			if fork, err := b.Open(req); err == nil {
				t.Cleanup(func() { b.Close(fork) })
				os.Chmod(locked, 0o755)
				fixture(t, fork.Dir, map[string]string{"a.txt": "a1"})
				c, cerr := b.Checkpoint(fork, "t1")
				if cerr == nil {
					if _, aerr := applyIn(t, fork, repo, Base, c.Name); aerr == nil {
						if _, serr := os.Stat(filepath.Join(repo, "data", "seed.sql")); serr != nil {
							t.Errorf("an apply from the fork removed data/seed.sql from the person's folder")
						}
					}
				}
				t.Fatalf("a fork over a folder its source saw and could not list now: opaque %v, want a refusal", fork.Opaque)
			} else if !errors.Is(err, errNotRead) {
				t.Fatalf("fork: %v, want %v", err, errNotRead)
			}
			os.Chmod(locked, 0o755)
			fork, err := b.Open(req)
			if err != nil {
				t.Fatalf("fork once it can be listed: %v", err)
			}
			t.Cleanup(func() { b.Close(fork) })
			fixture(t, fork.Dir, map[string]string{"a.txt": "a1"})
			c, err := b.Checkpoint(fork, "t1")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := applyIn(t, fork, repo, Base, c.Name); err != nil {
				t.Fatal(err)
			}
			if got := read(t, filepath.Join(repo, "data", "seed.sql")); got != "insert\n" {
				t.Fatalf("data/seed.sql after the fork's apply: %q", got)
			}
		})
	}
}

// topmost keeps no folder inside another, whatever sorts between them.
func TestTopmost(t *testing.T) {
	got := topmost([]string{"a/b", "a-b", "a", "c/d", "c/d", "a-b/x"})
	if want := []string{"a", "a-b", "c/d"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("topmost: %v, want %v", got, want)
	}
}
