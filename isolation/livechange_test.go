package isolation

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// The runner changes modes in a copy a turn may still write (a discard's
// modes, a removal's opening up). A folder the turn swaps for a link to a
// folder outside, after it was listed and before the change, changes
// nothing outside the copy.

// swapAt makes copyDir/d a link to outside when the runner is about to
// change the first path under d (beforeChange).
func swapAt(t *testing.T, copyDir, outside string) {
	t.Helper()
	d := filepath.Join(copyDir, "d")
	swapped := false
	beforeChange = func(rel string) {
		if swapped || len(rel) < 2 || rel[:2] != "d/" {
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
		beforeChange = func(string) {}
		if !swapped {
			t.Error("the runner changed nothing under d: the swap was not made")
		}
	})
}

func modeOf(t *testing.T, p string) os.FileMode {
	t.Helper()
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

// A discard sets each tracked file's mode to the checkpoint's: never the
// mode of a file outside the copy a swapped folder leads to.
func TestModesNeverChangeThroughASwappedFolder(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"d/token": "dummy"})
	_, s := open(t, Copy, src)
	if !s.hasShadow() {
		t.Skip("no private git on this copy")
	}
	outside := filepath.Join(t.TempDir(), "data")
	fixture(t, outside, map[string]string{"token": swapSecret})
	if err := os.Chmod(filepath.Join(outside, "token"), 0o600); err != nil {
		t.Fatal(err)
	}
	swapAt(t, s.Dir, outside)
	_ = s.reconcileModes(context.Background(), Base)
	if m := modeOf(t, filepath.Join(outside, "token")); m != 0o600 {
		t.Errorf("a file outside the copy has mode %o now: its mode was set through a swapped folder", m)
	}
}

// Removing a folder a turn may still write opens up what it holds: never a
// folder outside it that a swapped folder leads to.
func TestRemoveNeverOpensUpThroughASwappedFolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores a folder's mode, so the step that takes the right away does not fail")
	}
	p := filepath.Join(t.TempDir(), "cache")
	fixture(t, p, map[string]string{"d/sub/x": "x"})
	// A read-only folder makes the first os.RemoveAll fail.
	if err := os.Chmod(filepath.Join(p, "d", "sub"), 0o500); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "data")
	fixture(t, outside, map[string]string{"sub/token": swapSecret})
	if err := os.Chmod(filepath.Join(outside, "sub"), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		os.Chmod(filepath.Join(outside, "sub"), 0o700)
		os.Chmod(filepath.Join(p+".real", "sub"), 0o700)
		os.Chmod(filepath.Join(p, "d.real", "sub"), 0o700)
	})
	swapAt(t, p, outside)
	_ = removeAll(p)
	if m := modeOf(t, filepath.Join(outside, "sub")); m != 0o500 {
		t.Errorf("a folder outside has mode %o now: it was opened up through a swapped folder", m)
	}
	if _, err := os.Stat(filepath.Join(outside, "sub", "token")); err != nil {
		t.Errorf("a file outside is gone: %v", err)
	}
}
