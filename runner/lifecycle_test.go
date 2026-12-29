package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/queue"
)

// plentyFree is free space above every mark of any disk.
func plentyFree() (int64, error) { return 1 << 50, nil }

// ageAll sets the change time of every name under each of paths, and of the
// paths themselves, to at.
func ageAll(t *testing.T, at time.Time, paths ...string) {
	t.Helper()
	for _, root := range paths {
		err := filepath.WalkDir(root, func(p string, _ os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			return os.Chtimes(p, at, at)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// copyAt writes a recorded copy ws with a cache and temps, every part last
// changed at at.
func copyAt(t *testing.T, copies, ws string, at time.Time) {
	t.Helper()
	writeN(t, filepath.Join(copies, ws, "work.txt"), 1000)
	writeRecord(t, copies, ws, "")
	writeN(t, filepath.Join(copies, ".caches", ws, "go-build", "x"), 5000)
	writeN(t, filepath.Join(copies, ".temps", ws, "s", "y"), 5000)
	ageAll(t, at, filepath.Join(copies, ws), filepath.Join(copies, ".isolation", ws),
		filepath.Join(copies, ".caches", ws), filepath.Join(copies, ".temps", ws))
}

// With free space above the tight mark, a copy with no turn for 25 hours
// loses its caches and temps, and keeps its own files; one quiet for 23
// hours keeps all.
func TestTidyClearsCachesIdleOverADay(t *testing.T) {
	r, root := storageRunner(t)
	r.cfg.Storage.TestFree = plentyFree
	copies := filepath.Join(root, "work", "copies")
	now := time.Now()
	old, recent := "ws_0123456789abcdef", "ws_fedcba9876543210"
	copyAt(t, copies, old, now.Add(-25*time.Hour))
	copyAt(t, copies, recent, now.Add(-23*time.Hour))
	if d := r.readDisk(); d.state != queue.DiskOK {
		t.Fatalf("state %q, want ok", d.state)
	}
	r.tidy(context.Background(), now)

	for _, p := range []string{filepath.Join(copies, ".caches", old), filepath.Join(copies, ".temps", old)} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("%s: %v, want it cleared", p, err)
		}
	}
	for _, p := range []string{filepath.Join(copies, old, "work.txt"), filepath.Join(copies, ".isolation", old, "space.json"),
		filepath.Join(copies, ".caches", recent, "go-build", "x"), filepath.Join(copies, ".temps", recent, "s", "y")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s: %v, want it kept", p, err)
		}
	}
	if r.disk.freed[queue.StorageCaches] <= 0 || r.disk.freed[queue.StorageTemps] <= 0 {
		t.Errorf("freed %v, want the caches and temps counted", r.disk.freed)
	}
}

// A copy whose job ended within the day is not idle, though its folders'
// times are old: the runner's record of its last job counts, and a runner
// started again reads it.
func TestTidyKeepsCacheOfCopyUsedToday(t *testing.T) {
	r, root := storageRunner(t)
	r.cfg.Storage.TestFree = plentyFree
	copies := filepath.Join(root, "work", "copies")
	ws := "ws_0123456789abcdef"
	copyAt(t, copies, ws, time.Now().Add(-48*time.Hour))
	r.markUsed(keyOf(t, ws), time.Now())
	again := &Runner{cfg: r.cfg, meter: meter{kick: make(chan struct{}, 1)}}
	again.tidy(context.Background(), time.Now())
	if _, err := os.Stat(filepath.Join(copies, ".caches", ws, "go-build", "x")); err != nil {
		t.Errorf("the cache of a copy used now: %v, want it kept", err)
	}
}

// Under the tight mark, a copy whose job just ended, though a turn changed
// only nested files and left its folders' times old, is cleared after an
// older idle copy: the order reads the end of each copy's last job, and
// folder times only for a copy with no such record (Codex review of the disk
// step, runner/disk.go).
func TestTightOrderReadsTheLastJob(t *testing.T) {
	r, root := storageRunner(t)
	copies := filepath.Join(root, "work", "copies")
	used, idle := "ws_0123456789abcdef", "ws_fedcba9876543210"
	copyAt(t, copies, used, time.Now().Add(-48*time.Hour))
	copyAt(t, copies, idle, time.Now().Add(-10*time.Hour))
	r.markUsed(keyOf(t, used), time.Now())
	var order []string
	r.cfg.Logf = func(f string, a ...any) {
		line := fmt.Sprintf(f, a...)
		if strings.HasPrefix(line, "runner.disk_cleared kind="+queue.StorageCaches+" ") {
			for _, ws := range []string{used, idle} {
				if strings.Contains(line, "copy="+ws+" ") {
					order = append(order, ws)
				}
			}
		}
	}
	r.makeRoom(context.Background(), r.readDisk())
	if !slices.Equal(order, []string{idle, used}) {
		t.Fatalf("caches cleared in the order %q, want the idle copy %s first", order, idle)
	}
}

// A run log not written for 31 days goes; one of 29 days stays, and so does
// an old one whose session's job runs.
func TestTidyClearsRunLogsOverThirtyDays(t *testing.T) {
	r, root := storageRunner(t)
	r.cfg.Storage.TestFree = plentyFree
	runs := filepath.Join(root, "state", "logs", "runs")
	now := time.Now()
	old, recent, busy := filepath.Join(runs, "s_old.log"), filepath.Join(runs, "s_recent.log"), filepath.Join(runs, "s_busy.log")
	rotated := filepath.Join(root, "state", "logs", "runner.log.1")
	for _, p := range []string{old, recent, busy, rotated} {
		writeN(t, p, 4000)
	}
	ageAll(t, now.Add(-31*24*time.Hour), old, busy, rotated)
	ageAll(t, now.Add(-29*24*time.Hour), recent)
	r.meter.jobBegan(sessionTouch("s_busy"))
	r.tidy(context.Background(), now)
	if _, err := os.Lstat(old); !os.IsNotExist(err) {
		t.Errorf("the 31-day run log: %v, want it cleared", err)
	}
	for _, p := range []string{recent, busy, rotated} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s: %v, want it kept", p, err)
		}
	}
}

// homeOf makes a session home the runner made.
func homeOf(t *testing.T, root, session string) string {
	t.Helper()
	writeN(t, filepath.Join(root, "state", "homes-made", session), 10)
	p := filepath.Join(root, "work", "homes", "sessions", session)
	writeN(t, filepath.Join(p, ".claude", "settings.json"), 3000)
	return p
}

// A turn's temps under a temp root outside the runner's folder are cleared
// with its copy's; a foreign file beside them, another name's folder, and a
// folder of a space with no record stay. They count in the temps row.
func TestOutsideTempsClearedForeignKept(t *testing.T) {
	r, root := storageRunner(t)
	copies := filepath.Join(root, "work", "copies")
	outside := t.TempDir() // outside the runner's folder
	r.cfg.Storage.TempRoots = []string{outside}
	ws := "ws_0123456789abcdef"
	copyAt(t, copies, ws, time.Now())
	writeN(t, filepath.Join(outside, ws, "s_1", "go-build123", "a.test"), 8000)
	foreign := filepath.Join(outside, "notes.txt")
	writeN(t, foreign, 100)
	other := filepath.Join(outside, "go-build999", "b")
	writeN(t, other, 100)
	unrecorded := filepath.Join(outside, "ws_1111111111111111", "c")
	writeN(t, unrecorded, 100)
	if err := os.Symlink(filepath.Join(copies, ws), filepath.Join(outside, "ws_2222222222222222")); err != nil {
		t.Fatal(err)
	}

	rep := r.measureStorage(time.Now())
	if b := kindOf(t, rep, queue.StorageTemps).Bytes; b < 8000 {
		t.Errorf("temps %d bytes, want the outside temps counted", b)
	}
	r.makeRoom(context.Background(), r.readDisk())
	if _, err := os.Lstat(filepath.Join(outside, ws)); !os.IsNotExist(err) {
		t.Errorf("the turn's temps outside: %v, want them cleared", err)
	}
	for _, p := range []string{foreign, other, unrecorded, filepath.Join(copies, ws, "work.txt")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s: %v, want it kept", p, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(outside, "ws_2222222222222222")); err != nil {
		t.Errorf("a link in the root: %v, want it kept", err)
	}
	if got := isolation.OutsideTemps(outside, copies); len(got) != 0 {
		t.Errorf("outside temps after the clear: %+v, want none", got)
	}
}

// A copy's ignored build output comes with the clone of the folder it was
// made from (isolation's copy is one clonefile on APFS), and shares its
// blocks: the walk counts what is the copy's own, so a cloned file counts
// next to nothing, where its blocks would count it in full.
func TestWalkCountsClonedFilesByOwnBytes(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("private bytes are read on APFS only")
	}
	r, root := storageRunner(t)
	copies := filepath.Join(root, "work", "copies")
	ws := "ws_0123456789abcdef"
	writeRecord(t, copies, ws, "")
	src := filepath.Join(root, "work", "source.bin")
	writeN(t, src, 4<<20)
	dst := filepath.Join(copies, ws, "build", "out.bin")
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := isolation.Clone(src, dst); err != nil {
		t.Skipf("no clonefile on this disk: %v", err)
	}
	rep := r.measureStorage(time.Now())
	if b := kindOf(t, rep, queue.StorageCopies).Bytes; b >= 1<<20 {
		t.Errorf("copies %d bytes with a 4 MB clone, want it counted by its own bytes", b)
	}
}
