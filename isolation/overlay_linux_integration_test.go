//go:build integration && linux

package isolation

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/staysup/agentbus/racetest"
	"github.com/staysup/agentbus/workspace"
)

// The overlay round trip in a user and mount namespace, as a runner that is
// not root makes its copies: the mount options must be taken there, and a
// folder removed and made again is marked opaque under user.
func TestOverlayInUserNamespace(t *testing.T) {
	if os.Getenv("AGENTBUS_TEST_USERNS") == "1" {
		t.Skip("already in the namespace")
	}
	if os.Geteuid() == 0 {
		t.Skip("root mounts without a namespace")
	}
	var u unix.Utsname
	unix.Uname(&u)
	var major, minor int
	for i, f := range strings.SplitN(unix.ByteSliceToString(u.Release[:]), ".", 3)[:2] {
		n := 0
		for _, c := range f {
			if c < '0' || c > '9' {
				break
			}
			n = n*10 + int(c-'0')
		}
		if i == 0 {
			major = n
		} else {
			minor = n
		}
	}
	if major < 5 || (major == 5 && minor < 11) {
		t.Skip("overlay in a user namespace needs Linux 5.11")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^(TestOverlayRoundTrip|TestForkOfAnOverlayIsFrozenAtTheCall|TestOverlayWorktreeHasItsOwnRepo|TestOverlayWorktreeSubmoduleGetsNoRepo|TestOverlayNestedWorktreeLeavesThePersonsRepo|TestOverlayTurnGitBelowTheTopStaysOut|TestForkOfAnOverlayKeepsNestedRules|TestOverlayOldCopyCleanedOnLoad|TestOverlayOfACloneHasItsOwnRepo|TestOverlayForkRebuildsAFrozenTop)$", "-test.v", "-test.count=1")
	// The child skips the race exit pause (racetest).
	cmd.Env = racetest.Env(append(os.Environ(), "AGENTBUS_TEST_USERNS=1"))
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}},
	}
	out, err := cmd.CombinedOutput()
	if err != nil && cmd.ProcessState == nil {
		t.Skipf("no user namespace here: %v", err)
	}
	if err == nil && strings.Contains(string(out), overlayRefused) {
		// Made, but the namespace cannot mount an overlay: AppArmor's
		// restriction, as on Ubuntu 24.04 without a profile for this binary.
		// The child's own probe said so; its reason is in out.
		t.Skipf("the user namespace here cannot mount an overlay:\n%s", out)
	}
	if err != nil || !strings.Contains(string(out), "--- PASS: TestOverlayRoundTrip") ||
		!strings.Contains(string(out), "--- PASS: TestForkOfAnOverlayIsFrozenAtTheCall") {
		t.Fatalf("the round trip and the frozen fork in a user namespace: %v\n%s", err, out)
	}
}

// Review evt_2dc8f5f466e43e2e P3: a stop fails the overlay's scan of its
// snapshot; it does not leave the file out as if it were unreadable.
func TestScanFailsOnAStop(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git on PATH")
	}
	dir := t.TempDir()
	fixture(t, dir, map[string]string{"a.txt": "a"})
	s := &Space{ID: "job_1", Workdir: t.TempDir(), Dir: dir}
	stopped := func(string, string, fs.FileInfo) (string, error) { return "", context.Canceled }
	if _, err := scan(context.Background(), s, dir, stopped); !errors.Is(err, context.Canceled) {
		t.Fatalf("scan under a stop: %v", err)
	}
}

// The overlay's Base holds the files the copy backend's Base holds: the work,
// by the repo rules, never the folder's ignored build output.
func TestOverlayBaseHoldsTheWorkOnly(t *testing.T) {
	overlayOK(t)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git on PATH")
	}
	src := t.TempDir()
	commitIn(t, src, map[string]string{".gitignore": "dist/\n__pycache__/\n", "app.py": "v1\n"})
	forceAdd(t, src, map[string]string{"dist/index.js": "d1\n"})
	fixture(t, src, map[string]string{"dist/other.js": "o\n", "__pycache__/app.pyc": "p\n", "node_modules/pkg/index.js": "i\n"})
	age(t, src)
	_, s := open(t, Overlay, src)
	rec, err := readLower(s)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := s.trees().flatten(rec.Tree.Root)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := snap.Paths(), []string{".gitignore", "app.py", "dist/index.js"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("the Base holds %v, want %v", got, want)
	}
	if rec.Files != 3 {
		t.Fatalf("the Base counts %d files, want 3", rec.Files)
	}
}

// A copy made before the repo rules recorded ignored files in its Base. A
// checkpoint keeps what the one before it holds, as the copy backend does, so
// those stay the work; only a file the record does not hold yet is put to the
// rules.
func TestOverlayKeepsWhatTheRecordHolds(t *testing.T) {
	overlayOK(t)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git on PATH")
	}
	src := t.TempDir()
	commitIn(t, src, map[string]string{"app.py": "v1\n"})
	age(t, src)
	_, s := open(t, Overlay, src)
	tr := s.trees()
	ed := tr.edit(emptyTree, 0)
	if err := ed.set("node_modules/pkg/index.js", workspace.File{Mode: 0o644}); err != nil {
		t.Fatal(err)
	}
	root, _ := ed.finish()
	if err := tr.flush(); err != nil {
		t.Fatal(err)
	}
	fixture(t, s.Dir, map[string]string{
		"inner/new.txt": "n\n", "node_modules/pkg/index.js": "i\n", "node_modules/new.js": "n\n"})
	files := []string{"inner/new.txt", "node_modules/pkg/index.js", "node_modules/new.js"}
	work, err := s.workIn(tr, &treeState{Root: root}, files)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"inner/new.txt": true, "node_modules/pkg/index.js": true}
	if !reflect.DeepEqual(work, want) {
		t.Fatalf("the work is %v, want %v", work, want)
	}
}

// A checkpoint asks git only about a file the record does not hold yet: a turn
// that edits files the Base holds starts no git process.
func TestOverlayCheckpointAsksGitOnlyAboutNewFiles(t *testing.T) {
	overlayOK(t)
	runs := countGit(t)
	src := t.TempDir()
	commitIn(t, src, map[string]string{".gitignore": "node_modules/\n", "app.py": "v1\n"})
	age(t, src)
	b, s := open(t, Overlay, src)
	opened := runs()
	fixture(t, s.Dir, map[string]string{"app.py": "v2\n"})
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	if n := runs() - opened; n != 0 {
		t.Errorf("a checkpoint of an edit to a file the Base holds started %d git processes, want none", n)
	}
	fixture(t, s.Dir, map[string]string{"node_modules/new.js": "n\n"})
	if _, err := b.Checkpoint(s, "t2"); err != nil {
		t.Fatal(err)
	}
	if runs()-opened == 0 {
		t.Error("a checkpoint of a new file started no git process: the count is not counting")
	}
}

// A stop during a checkpoint ends it with the stop's error and records nothing.
func TestOverlayCheckpointStoppedRecordsNothing(t *testing.T) {
	overlayOK(t)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git on PATH")
	}
	src := t.TempDir()
	commitIn(t, src, map[string]string{"app.py": "v1\n"})
	age(t, src)
	b, s := open(t, Overlay, src)
	stop, cancel := context.WithCancel(context.Background())
	s.stop = stop
	fixture(t, s.Dir, map[string]string{"new.txt": "n\n"})
	cancel()
	if _, err := b.Checkpoint(s, "t1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("a checkpoint after a stop answered %v, want the stop's error", err)
	}
	if got := names(t, b, s); !reflect.DeepEqual(got, []string{Base}) {
		t.Errorf("checkpoints after a stopped one: %v, want only the Base", got)
	}
}

// An overlay copy is asked for what the copy backend is asked for, git, so
// with none on PATH it fails to open, as the copy backend does, and leaves no
// copy. It does not fall back to a copy that would fail the same way.
func TestOverlayNeedsGitToOpen(t *testing.T) {
	overlayOK(t)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git on PATH")
	}
	src := t.TempDir()
	commitIn(t, src, map[string]string{"app.py": "v1\n"})
	ref, _ := lenderFor(t, src)
	t.Setenv("PATH", t.TempDir())
	workdir := filepath.Join(t.TempDir(), "worktrees")
	b, _ := Get(Overlay)
	s, err := b.Open(Request{ID: "job_1", Workdir: workdir, Folder: src, Ref: ref})
	if err == nil {
		b.Close(s)
	}
	var unavailable *Unavailable
	if err == nil || errors.As(err, &unavailable) {
		t.Fatalf("open with no git answered %v, want a failure that is not Unavailable", err)
	}
	if _, err := Load(workdir, filepath.Join(workdir, "job_1")); !errors.Is(err, ErrNoSpace) {
		t.Errorf("a copy was left after the failed open: %v", err)
	}
}
