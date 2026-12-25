package isolation

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A turn writes its copy while the runner reads it. Whatever it swaps in
// while a checkpoint, a fork or a frozen copy reads it, nothing outside the
// copy is read: a folder that becomes a link to a folder outside, after it
// was listed and before its files are read, records none of that folder's
// content, in a checkpoint, its diff, a fork made from it or a copy of it.

const swapSecret = "SECRET-outside-the-copy-0123456789"

// swapOnRead makes d a link to outside when the runner is about to read the
// first file of d, after d was listed: the moment the turn's change is
// looked for (beforeRead). outside holds files named as d's, one with the
// secret.
func swapOnRead(t *testing.T, copyDir string) {
	t.Helper()
	outside := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	fixture(t, outside, map[string]string{"a": "a", "token": swapSecret + "\n"})
	d := filepath.Join(copyDir, "d")
	fixture(t, copyDir, map[string]string{"d/a": "a", "d/token": "dummy\n"})
	swapped := false
	beforeRead = func(rel string) {
		if !strings.HasPrefix(rel, "d/") || swapped {
			return
		}
		swapped = true
		if err := os.Rename(d, d+".real"); err != nil {
			t.Errorf("swap: %v", err)
			return
		}
		if err := os.Symlink(outside, d); err != nil {
			t.Errorf("swap: %v", err)
		}
	}
	t.Cleanup(func() {
		beforeRead = func(string) {}
		if !swapped {
			t.Error("the runner never read a file of d: the swap was not made")
		}
	})
}

// putBack undoes the swap, as the turn would, so the copy looks as before.
func putBack(t *testing.T, copyDir string) {
	t.Helper()
	d := filepath.Join(copyDir, "d")
	if fi, err := os.Lstat(d); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
		if err := os.Remove(d); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(d+".real", d); err != nil {
			t.Fatal(err)
		}
	}
}

// noSecretUnder fails when a file under dir holds the secret.
func noSecretUnder(t *testing.T, what, dir string) {
	t.Helper()
	filepath.WalkDir(dir, func(p string, de fs.DirEntry, err error) error {
		if err != nil || !de.Type().IsRegular() {
			return nil
		}
		if b, err := os.ReadFile(p); err == nil && strings.Contains(string(b), swapSecret) {
			rel, _ := filepath.Rel(dir, p)
			t.Errorf("%s holds a file from outside the copy, at %s", what, rel)
		}
		return nil
	})
}

// checkSwapped checkpoints s with the swap made during the read, and holds
// the checkpoint, its diff and a fork of it to the copy's own content.
func checkSwapped(t *testing.T, b Backend, s *Space) {
	t.Helper()
	swapOnRead(t, s.Dir)
	cp, err := b.Checkpoint(s, "t_swap")
	putBack(t, s.Dir)
	noSecretStored(t, s)
	if err != nil {
		// Refusing to record what it could not read is safe too.
		t.Logf("checkpoint refused: %v", err)
		return
	}
	c, err := b.Diff(s, Base, cp.Name)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range c.Files {
		if f.Content != nil && strings.Contains(*f.Content, swapSecret) || f.Diff != nil && strings.Contains(*f.Diff, swapSecret) {
			t.Errorf("the diff of %s shows a file from outside the copy", f.Path)
		}
	}
	cb, _ := Get(Copy)
	fork, err := cb.Open(Request{ID: "job_2", Workdir: s.Workdir, From: s, FromCheckpoint: cp.Name})
	if err != nil {
		t.Fatalf("fork: %v", err)
	}
	t.Cleanup(func() { cb.Close(fork) })
	noSecretUnder(t, "the fork", fork.Dir)
}

// The copy's own checkpoints: the private git of a copy (macOS and any disk
// without an overlay), and the overlay's layer where this machine mounts one.
func TestCheckpointNeverReadsThroughASwappedFolder(t *testing.T) {
	for _, name := range openBackends(t) {
		t.Run(name, func(t *testing.T) {
			src := t.TempDir()
			fixture(t, src, map[string]string{"a.txt": "a"})
			b, s := open(t, name, src)
			checkSwapped(t, b, s)
		})
	}
}

// The tree checkpoints a copy with no private git keeps (checkpoint, as
// the overlay keeps them too), on every machine.
func TestTreeCheckpointNeverReadsThroughASwappedFolder(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "a"})
	b, s := open(t, Copy, src)
	s.Shadow = false
	if _, err := b.Checkpoint(s, Base); err != nil {
		t.Fatal(err)
	}
	swapOnRead(t, s.Dir)
	cp, err := b.Checkpoint(s, "t_swap")
	putBack(t, s.Dir)
	noSecretStored(t, s)
	if err != nil {
		t.Logf("checkpoint refused: %v", err)
		return
	}
	c, err := b.Diff(s, Base, cp.Name)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range c.Files {
		if f.Content != nil && strings.Contains(*f.Content, swapSecret) || f.Diff != nil && strings.Contains(*f.Diff, swapSecret) {
			t.Errorf("the diff of %s shows a file from outside the copy", f.Path)
		}
	}
}

// noSecretStored fails when what s keeps (its saved files, every object of
// its private git, referenced or not) holds the secret.
func noSecretStored(t *testing.T, s *Space) {
	t.Helper()
	noSecretUnder(t, "the saved files", s.objectDir())
	if !s.hasShadow() {
		return
	}
	out, _, _, err := s.runGit(context.Background(), "cat-file", "--batch-all-objects", "--batch")
	if err != nil {
		t.Fatalf("reading the private git's objects: %v", err)
	}
	if strings.Contains(string(out), swapSecret) {
		t.Error("the private git holds a file from outside the copy")
	}
}

// A copy of a copy file by file (a frozen copy for a fork where the disk
// clones no folder, a kept copy) reads the source as it reads a copy.
func TestCopyTreeNeverReadsThroughASwappedFolder(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "a"})
	swapOnRead(t, src)
	dst := filepath.Join(t.TempDir(), "c")
	if _, _, err := copyTree(context.Background(), src, dst); err != nil {
		t.Logf("copy refused: %v", err)
	}
	noSecretUnder(t, "the copy", dst)
}

// A copy file by file sets each folder's mode and time once it is filled:
// only on the folders it made, never through a link it copied. A source
// whose link becomes a folder between the two passes changes nothing
// outside the copy.
func TestCopyTreeModesNeverFollowACopiedLink(t *testing.T) {
	src := t.TempDir()
	outside := filepath.Join(t.TempDir(), "data")
	if err := os.Mkdir(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Unix(1_000_000_000, 0)
	if err := os.Chtimes(outside, old, old); err != nil {
		t.Fatal(err)
	}
	x := filepath.Join(src, "x")
	if err := os.Symlink(outside, x); err != nil {
		t.Fatal(err)
	}
	beforeModes = func() {
		if err := os.Remove(x); err != nil {
			t.Errorf("swap: %v", err)
			return
		}
		if err := os.Mkdir(x, 0o777); err != nil {
			t.Errorf("swap: %v", err)
		}
		if err := os.Chmod(x, 0o777); err != nil {
			t.Errorf("swap: %v", err)
		}
	}
	t.Cleanup(func() { beforeModes = func() {} })
	dst := filepath.Join(t.TempDir(), "c")
	if _, _, err := copyTree(context.Background(), src, dst); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(outside)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o700 {
		t.Errorf("a folder outside the copy has mode %o now: set through a copied link", fi.Mode().Perm())
	}
	if !fi.ModTime().Equal(old) {
		t.Errorf("a folder outside the copy has time %v now: set through a copied link", fi.ModTime())
	}
}

// A folder made unreadable after the listing fails the checkpoint, whether
// it happens before the stat pass (afterWalk) or before a file is read
// (beforeRead): its changed file is never left out as if it had gone.
func TestCheckpointFailsOnAnUnreadableFolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a folder with no permissions, so an unreadable folder cannot be made")
	}
	for _, when := range []string{"stat pass", "read"} {
		t.Run(when, func(t *testing.T) {
			src := t.TempDir()
			fixture(t, src, map[string]string{"d/f.txt": "one"})
			b, s := open(t, Copy, src)
			if _, err := b.Checkpoint(s, "t0"); err != nil {
				t.Fatal(err)
			}
			fixture(t, s.Dir, map[string]string{"d/f.txt": "two"})
			d := filepath.Join(s.Dir, "d")
			hidden := false
			hide := func() {
				if !hidden {
					hidden = true
					os.Chmod(d, 0)
				}
			}
			if when == "stat pass" {
				afterWalk = hide
			} else {
				beforeRead = func(rel string) {
					if strings.HasSuffix(filepath.ToSlash(rel), "d/f.txt") {
						hide()
					}
				}
			}
			defer func() { afterWalk, beforeRead = func() {}, func(string) {} }()
			cp, err := b.Checkpoint(s, "t1")
			os.Chmod(d, 0o755)
			if !hidden {
				t.Fatal("the folder was never made unreadable: the checkpoint did not reach the hook")
			}
			if err != nil {
				return // refused: nothing kept that the copy does not hold
			}
			if cp.Name != "t1" {
				t.Fatal("the checkpoint recorded no change: d/f.txt was taken as gone")
			}
			if got := changesetNames(t, s, "t1"); !slices.Contains(got, "d/f.txt") {
				t.Fatalf("the checkpoint's changes %v lack d/f.txt", got)
			}
		})
	}
}

// A link at the top of what is copied file by file is refused, never
// followed: a git store whose objects folder is a link gives no repo, and
// nothing is read through the link (CI on Linux, 2026-12-18: copyTree opened
// the link's target and copied the store whole). Callers resolve the
// folder they mean first (Copy's and the overlay's Open).
func TestCopyTreeRefusesALinkAtItsTop(t *testing.T) {
	moved := t.TempDir()
	fixture(t, moved, map[string]string{"pack/p.pack": "p"})
	src := filepath.Join(t.TempDir(), "objects")
	if err := os.Symlink(moved, src); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "objects")
	if _, _, err := copyTree(context.Background(), src, dst); err == nil {
		t.Fatal("a link at the top was copied")
	}
	if _, err := os.Lstat(dst); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the refused copy left something at its top: %v", err)
	}
}

// A folder named through a link is copied from its real path on every
// backend, the overlay too: the copy's top is a folder, never a link to the
// person's, and the person's .git, top and nested, is left as it was (Fable
// review, 2026-12-18: the overlay's lower layer became a link to the folder,
// and the copy's own repo was built in the person's).
func TestLinkedFolderLeavesThePersonsGit(t *testing.T) {
	for _, name := range openBackends(t) {
		t.Run(name, func(t *testing.T) {
			real := t.TempDir()
			fixture(t, real, map[string]string{"code": "c", "sub/s.txt": "s"})
			gitInit(t, filepath.Join(real, "sub"))
			gitInit(t, real)
			link := filepath.Join(t.TempDir(), "link")
			if err := os.Symlink(real, link); err != nil {
				t.Fatal(err)
			}
			before := stateUnder(t, real)
			_, s := open(t, name, link)
			if fi, err := os.Lstat(s.Dir); err != nil || !fi.IsDir() {
				t.Fatalf("the copy's top is not a folder: %v", err)
			}
			fixture(t, s.Dir, map[string]string{"code": "copy"})
			sameTree(t, "the person's folder", real, before)
		})
	}
}
