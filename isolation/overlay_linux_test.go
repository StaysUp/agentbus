package isolation

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// overlayRefused starts the skip of a test where this process cannot mount
// an overlay. TestOverlayInUserNamespace reads it in its child's output, so
// it never depends on the probe's words for the person, which change.
const overlayRefused = "this process cannot mount an overlay: "

// overlayOK skips a test where this process cannot mount an overlay.
func overlayOK(t *testing.T) {
	t.Helper()
	if why := overlayWhy(t.TempDir()); why != "" {
		t.Skip(overlayRefused + why)
	}
}

// The overlay's own round trip: every kind of change a turn makes shows in
// the diff and applies, a removed folder and a folder made again over a
// removed one included.
func TestOverlayRoundTrip(t *testing.T) {
	overlayOK(t)
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "a1", "sub/b.txt": "b1", "dir/x.txt": "x", "dir/y.txt": "y",
		"redo/old.txt": "o", "keep.txt": "k"})
	os.Symlink("a.txt", filepath.Join(src, "link"))
	age(t, src)
	b, s := open(t, Overlay, src)
	if s.Backend != Overlay || s.Method != MethodOverlay || !mounted(s.Root) {
		t.Fatalf("not an overlay: %+v", s)
	}
	fixture(t, s.Dir, map[string]string{"a.txt": "a2", "new/c.txt": "c1"})
	os.Remove(filepath.Join(s.Dir, "sub", "b.txt"))
	os.RemoveAll(filepath.Join(s.Dir, "dir"))
	os.RemoveAll(filepath.Join(s.Dir, "redo"))
	fixture(t, s.Dir, map[string]string{"redo/fresh.txt": "f"})
	os.Remove(filepath.Join(s.Dir, "link"))
	os.Symlink("new/c.txt", filepath.Join(s.Dir, "link"))
	os.Chmod(filepath.Join(s.Dir, "keep.txt"), 0o755)
	if read(t, filepath.Join(src, "a.txt")) != "a1" {
		t.Fatal("an edit of the copy reached the folder")
	}
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	c, err := b.Diff(s, Base, "t1")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range c.Files {
		got[f.Path] = f.Change
	}
	want := map[string]string{"a.txt": "modified", "new/c.txt": "added", "sub/b.txt": "deleted", "dir/x.txt": "deleted",
		"dir/y.txt": "deleted", "redo/old.txt": "deleted", "redo/fresh.txt": "added", "link": "modified", "keep.txt": "modified"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("diff %v, want %v", got, want)
	}
	for _, f := range c.Files {
		if f.Path == "link" && (f.OldKind != "link" || f.OldLinkTarget != "a.txt" || f.Kind != "link" || f.LinkTarget != "new/c.txt") {
			t.Fatalf("overlay link change: %+v", f)
		}
	}
	if _, err := applyIn(t, s, src, Base, "t1"); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(src, "a.txt")) != "a2" || read(t, filepath.Join(src, "redo", "fresh.txt")) != "f" ||
		read(t, filepath.Join(src, "dir", "x.txt")) != "<missing>" || read(t, filepath.Join(src, "redo", "old.txt")) != "<missing>" {
		t.Fatal("the folder does not hold the turn's changes")
	}
	if err := b.Close(s); err != nil {
		t.Fatal(err)
	}
	if mounted(s.Root) {
		t.Fatal("still mounted after Close")
	}
	if _, err := os.Stat(s.state()); !os.IsNotExist(err) {
		t.Fatalf("the space's record is left after Close: %v", err)
	}
}

// Each session owns its snapshot: two sessions of one folder share no file
// of their record, a change in the folder reaches only a session made after
// it, and closing one leaves the other whole.
func TestOverlaySnapshotOwned(t *testing.T) {
	overlayOK(t)
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "a1", "d/b.txt": "b1", "old/x.txt": "x"})
	age(t, src)
	work := filepath.Join(t.TempDir(), "w")
	b, _ := Get(Overlay)
	openID := func(id string) *Space {
		s, err := b.Open(Request{ID: id, Workdir: work, Folder: src})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s1 := openID("job_1")
	// The person changes their folder: only a later session sees it.
	fixture(t, src, map[string]string{"a.txt": "a2 longer", "new/n.txt": "n"})
	os.RemoveAll(filepath.Join(src, "old"))
	s2 := openID("job_2")
	for p, want := range map[string]string{"a.txt": "a1", "new/n.txt": "<missing>", "old/x.txt": "x"} {
		if got := read(t, filepath.Join(s1.Dir, p)); got != want {
			t.Errorf("%s in the first copy: %q, want %q", p, got, want)
		}
	}
	for p, want := range map[string]string{"a.txt": "a2 longer", "new/n.txt": "n", "old/x.txt": "<missing>"} {
		if got := read(t, filepath.Join(s2.Dir, p)); got != want {
			t.Errorf("%s in the second copy: %q, want %q", p, got, want)
		}
	}
	if s1.lowerDir() == s2.lowerDir() || !strings.HasPrefix(s1.lowerDir(), s1.state()+string(filepath.Separator)) {
		t.Fatalf("snapshots %s and %s", s1.lowerDir(), s2.lowerDir())
	}
	// The new copy's Base is the folder now: nothing to apply, no conflict.
	fixture(t, s2.Dir, map[string]string{"d/b.txt": "b2"})
	b.Checkpoint(s2, "t1")
	if c, _ := b.Diff(s2, Base, "t1"); c.Count != 1 {
		t.Fatalf("diff %+v", c)
	}
	if _, err := applyIn(t, s2, src, Base, "t1"); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(s1); err != nil {
		t.Fatal(err)
	}
	if read(t, filepath.Join(s2.Dir, "a.txt")) != "a2 longer" {
		t.Fatal("closing one session changed another")
	}
	b.Close(s2)
	if left, _ := os.ReadDir(filepath.Join(work, stateFolder)); len(left) != 0 {
		t.Fatalf("left in the store after every Close: %d", len(left))
	}
}

// A store a build before session-owned snapshots left: its shared layers go
// once no space record names them.
func TestOverlayOldLayersRemoved(t *testing.T) {
	work := t.TempDir()
	old := filepath.Join(work, stateFolder, oldLayers, "1")
	os.MkdirAll(old, 0o700)
	os.MkdirAll(filepath.Join(work, stateFolder, "job_old"), 0o700)
	os.WriteFile(filepath.Join(work, stateFolder, "job_old", "space.json"), []byte(`{"id":"job_old","layers":[1]}`), 0o600)
	if err := removeOldLayers(work); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatal("layers a space still names were removed")
	}
	os.RemoveAll(filepath.Join(work, stateFolder, "job_old"))
	if err := removeOldLayers(work); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(work, stateFolder, oldLayers)); !os.IsNotExist(err) {
		t.Fatal("old layers left")
	}
}

// After a restart the mount is gone; the next checkpoint mounts it again
// over the same upper layer, and the turn's edits are there.
func TestOverlayRemount(t *testing.T) {
	overlayOK(t)
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "a1"})
	b, s := open(t, Overlay, src)
	fixture(t, s.Dir, map[string]string{"a.txt": "a2"})
	if err := unmountAll(s.Root); err != nil {
		t.Fatal(err)
	}
	again, err := Load(s.Workdir, s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Checkpoint(again, "t1"); err != nil {
		t.Fatal(err)
	}
	if !mounted(s.Root) || read(t, filepath.Join(s.Dir, "a.txt")) != "a2" {
		t.Fatal("not mounted again with the turn's edit")
	}
	// A job that only reads the copy, such as a review, mounts it with
	// Remount.
	if _, err := Unmount(s.Workdir); err != nil || mounted(s.Root) {
		t.Fatalf("not unmounted: %v", err)
	}
	// Jobs of one session mount it at once: each succeeds, and it is
	// mounted once.
	errs := make(chan error, 4)
	for range 4 {
		go func() { errs <- Remount(again) }()
	}
	for range 4 {
		if err := <-errs; err != nil {
			t.Fatalf("a remount at once with others: %v", err)
		}
	}
	if !mounted(s.Root) || read(t, filepath.Join(s.Dir, "a.txt")) != "a2" {
		t.Fatal("not mounted again by Remount")
	}
	points, _ := overlayMounts()
	if n := len(slices.DeleteFunc(points, func(p string) bool { return p != s.Root })); n != 1 {
		t.Fatalf("mounted %d times", n)
	}
	b.Close(again)
}

// A folder removed and made again is marked opaque under user., as every
// mount takes userxattr. A trusted. mark, or user. marked "x" (Linux 6.7
// and later: a folder holding xattr whiteouts), is not opaque.
func TestOpaqueMark(t *testing.T) {
	dir := t.TempDir()
	if opaque(dir) {
		t.Fatal("a plain folder reads as opaque")
	}
	if err := unix.Lsetxattr(dir, "user.overlay.opaque", []byte("y"), 0); err != nil {
		t.Skipf("this disk takes no user. xattrs: %v", err)
	}
	if !opaque(dir) {
		t.Fatal("user.overlay.opaque=y not read as opaque")
	}
	other := t.TempDir()
	unix.Lsetxattr(other, "user.overlay.opaque", []byte("x"), 0)
	if opaque(other) {
		t.Fatal(`opaque "x" read as opaque`)
	}
	root := t.TempDir()
	if err := unix.Lsetxattr(root, "trusted.overlay.opaque", []byte("y"), 0); err != nil {
		t.Skipf("trusted. xattrs need root: %v", err)
	}
	if opaque(root) {
		t.Fatal("a trusted. mark read as opaque")
	}
}

// Unmount takes every copy in the workdir off its mount and keeps its
// files: the session's next checkpoint mounts it again with its edits. A
// mount outside the workdir is left alone.
func TestUnmountKeepsTheSession(t *testing.T) {
	overlayOK(t)
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "a1"})
	b, s := open(t, Overlay, src)
	_, other := open(t, Overlay, src)
	fixture(t, s.Dir, map[string]string{"a.txt": "a2"})
	n, err := Unmount(s.Workdir)
	if err != nil || n != 1 || mounted(s.Root) {
		t.Fatalf("unmounted %d, %v; still mounted: %v", n, err, mounted(s.Root))
	}
	if !mounted(other.Root) {
		t.Fatal("a mount in another workdir was unmounted")
	}
	// overlayfs's work folder, mode 000 while mounted, can be removed.
	if fi, err := os.Stat(filepath.Join(s.state(), "w", "work")); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("the work folder: %v %v", fi, err)
	}
	if n, err := Unmount(s.Workdir); err != nil || n != 0 {
		t.Fatalf("a second unmount: %d, %v", n, err)
	}
	again, err := Load(s.Workdir, s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Checkpoint(again, "t1"); err != nil {
		t.Fatal(err)
	}
	if !mounted(s.Root) || read(t, filepath.Join(s.Dir, "a.txt")) != "a2" {
		t.Fatal("not mounted again with the turn's edit")
	}
	b.Close(again)
}

func TestUnescapeMount(t *testing.T) {
	for in, want := range map[string]string{`/a/b`: "/a/b", `/a\040b`: "/a b", `/a\134b`: `/a\b`, `/a\04`: `/a\04`} {
		if got := unescapeMount(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// Review evt_2dc8f5f466e43e2e P3: a stop fails the overlay's scan of its
// snapshot; it does not leave the file out as if it were unreadable.
func TestScanFailsOnAStop(t *testing.T) {
	dir := t.TempDir()
	fixture(t, dir, map[string]string{"a.txt": "a"})
	stopped := func(string, string, fs.FileInfo) (string, error) { return "", context.Canceled }
	if _, err := scan(dir, stopped); !errors.Is(err, context.Canceled) {
		t.Fatalf("scan under a stop: %v", err)
	}
}

// An overlay keeps no private git: frozen at the call (forkFrozenAtTheCall).
// TestOverlayInUserNamespace runs it again in a user namespace, as a runner
// that is not root makes its copies.
func TestForkOfAnOverlayIsFrozenAtTheCall(t *testing.T) {
	overlayOK(t)
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "a0", "cache/obj": "o0"})
	age(t, src)
	_, s := open(t, Overlay, src)
	if s.Backend != Overlay || !mounted(s.Root) {
		t.Fatalf("not an overlay: %+v", s)
	}
	forkFrozenAtTheCall(t, s)
}

// A copy of a git worktree on the overlay backend has a repo of its own, as
// on the copy backend, and so does a fork of it (standalone_test.go).
func TestOverlayWorktreeHasItsOwnRepo(t *testing.T) {
	overlayOK(t)
	t.Run("copy", func(t *testing.T) { worktreeOwnRepo(t, Overlay) })
	t.Run("fork", func(t *testing.T) { forkWorktreeOwnRepo(t, Overlay) })
}

// Fable review round 2, P1: on the overlay, which left out only the top
// .git, a repo built in a worktree's submodule was recorded as the work, and
// Apply would write it into the person's folder. Since 0.6.11 no .git is kept
// below the top on any backend (nestedgit.go): the submodule gets none.
func TestOverlayWorktreeSubmoduleGetsNoRepo(t *testing.T) {
	overlayOK(t)
	main, wt, lib := worktreeWithSubmodule(t)
	b, s := open(t, Overlay, wt)
	if exists(filepath.Join(s.Dir, "sub", ".git")) {
		t.Fatal("the overlay's submodule keeps a .git")
	}
	noPathOut(t, s.Dir, main, wt, lib)
	fixture(t, filepath.Join(s.Dir, "sub"), map[string]string{"turn.txt": "turn\n"})
	submoduleApplies(t, b, s, wt)
}

// The two .git P1s of 2026-12-02 on the overlay: a worktree made inside the
// person's folder, and a turn's git init and hook edit below the top.
func TestOverlayNestedWorktreeLeavesThePersonsRepo(t *testing.T) {
	overlayOK(t)
	nestedWorktreeLeavesRepo(t, Overlay)
}

func TestOverlayTurnGitBelowTheTopStaysOut(t *testing.T) {
	overlayOK(t)
	turnGitStaysOut(t, Overlay)
}

func TestForkOfAnOverlayKeepsNestedRules(t *testing.T) {
	overlayOK(t)
	forkKeepsNestedRules(t, Overlay)
}

// Codex review, P1 (2026-12-04), on the overlay: an overlay made before
// 0.6.11 holds a nested worktree's .git file, in its snapshot or in its
// upper layer. Loading it cleans it, through the mount when mounted (a
// whiteout over the snapshot's), else in the layers themselves.
func TestOverlayOldCopyCleanedOnLoad(t *testing.T) {
	overlayOK(t)
	for _, mountedNow := range []bool{true, false} {
		main := t.TempDir()
		commitIn(t, main, map[string]string{"a.txt": "a\n", ".gitignore": ".worktrees/\n"})
		gitDo(t, main, "worktree", "add", "-q", "-b", "side", filepath.Join(main, ".worktrees", "x"))
		pointer := read(t, filepath.Join(main, ".worktrees", "x", ".git"))
		_, s := open(t, Overlay, main)
		// One in the snapshot, one a turn made in the upper layer, written
		// while nothing is mounted (a layer changed under a mount is not
		// what the mount shows).
		if err := unmountAll(s.Root); err != nil {
			t.Fatal(err)
		}
		fixture(t, s.lowerDir(), map[string]string{".worktrees/x/.git": pointer})
		fixture(t, filepath.Join(s.state(), "u"), map[string]string{"made/.git": pointer, "made/f.txt": "f\n"})
		if mountedNow {
			if err := mountSpace(s); err != nil {
				t.Fatal(err)
			}
		}
		s.NoGitBelow = false
		if err := s.save(); err != nil {
			t.Fatal(err)
		}
		got, err := LoadID(s.Workdir, s.ID)
		if err != nil || !got.NoGitBelow {
			t.Fatalf("mounted %v: load: %v", mountedNow, err)
		}
		if err := mountSpace(got); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{".worktrees/x/.git", "made/.git"} {
			if exists(filepath.Join(s.Dir, filepath.FromSlash(p))) {
				t.Fatalf("mounted %v: the old overlay keeps %s", mountedNow, p)
			}
		}
		if read(t, filepath.Join(s.Dir, "made", "f.txt")) != "f\n" {
			t.Fatalf("mounted %v: the turn's file went", mountedNow)
		}
	}
}

func TestOverlayOfACloneHasItsOwnRepo(t *testing.T) {
	overlayOK(t)
	cloneOwnRepo(t, Overlay)
}

func TestOverlayForkRebuildsAFrozenTop(t *testing.T) {
	overlayOK(t)
	forkRebuildsAFrozenTop(t, func(t *testing.T, folder string) (Backend, *Space) { return open(t, Overlay, folder) })
}
