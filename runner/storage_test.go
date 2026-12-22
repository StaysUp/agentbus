package runner

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/store"
)

// storageRunner is a runner whose folder is laid out as the command lays it
// out (cmd/agentbus/runnerfolder.go), with nothing in it yet.
func storageRunner(t *testing.T) (*Runner, string) {
	t.Helper()
	root := t.TempDir()
	state, work := filepath.Join(root, "state"), filepath.Join(root, "work")
	for _, d := range []string{state, filepath.Join(state, "homes-made", "agents"), filepath.Join(state, "logs"),
		filepath.Join(work, "copies"), filepath.Join(work, "homes", "sessions"), filepath.Join(work, "homes", "agents")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	st, err := store.Open(filepath.Join(state, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	eng, err := run.New(run.Config{Store: st, BaseURL: "http://127.0.0.1:1", ToolsFiles: t.TempDir(),
		Homes: filepath.Join(work, "homes", "sessions"), AgentHomes: filepath.Join(work, "homes", "agents"),
		HomesMade: filepath.Join(state, "homes-made"), TurnTempRoot: filepath.Join(root, "ab"), TurnTempOwner: state})
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{cfg: Config{Engine: eng, Workdir: filepath.Join(work, "copies"), Logf: t.Logf,
		Storage: &Storage{State: state, Work: work, Store: filepath.Join(state, "events.db"),
			BlobCache: filepath.Join(state, "blob-cache"), Logs: filepath.Join(state, "logs"), TestFree: func() (int64, error) { return 1, nil }}},
		meter: meter{kick: make(chan struct{}, 1)}}
	return r, root
}

func writeN(t *testing.T, p string, n int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, make([]byte, n), 0o600); err != nil {
		t.Fatal(err)
	}
}

func kindOf(t *testing.T, rep *queue.StorageReport, k string) queue.StorageKind {
	t.Helper()
	row, ok := rep.Kind(k)
	if !ok {
		t.Fatalf("no %s row in %+v", k, rep)
	}
	return row
}

func count(row queue.StorageKind) int {
	if row.Count == nil {
		return -1
	}
	return *row.Count
}

// Each kind is counted where the runner keeps it, by its record: a copy
// with its record, an agent home and a session home with theirs; a copy,
// a home or a name in work/ with no record is unrecorded, and is left
// where it is.
func TestStorageKinds(t *testing.T) {
	r, root := storageRunner(t)
	work, state := filepath.Join(root, "work"), filepath.Join(root, "state")
	copies := filepath.Join(work, "copies")
	ws := "ws_0123456789abcdef"
	writeN(t, filepath.Join(copies, ws, "a.txt"), 10000)
	writeRecord(t, copies, ws, "")
	writeN(t, filepath.Join(copies, ".caches", ws, "go", "x"), 5000)
	writeN(t, filepath.Join(copies, ".temps", ws, "t1", "y"), 5000)
	writeN(t, filepath.Join(copies, ".files", ws, "ses_1", "shot.png"), 5000)
	writeN(t, filepath.Join(copies, "ws_fedcba9876543210", "b.txt"), 1000) // no record
	agent, session := "0123456789abcdef0123456789abcdef", "fedcba9876543210fedcba9876543210"
	writeN(t, filepath.Join(work, "homes", "agents", agent, ".claude", "c"), 3000)
	writeN(t, filepath.Join(state, "homes-made", "agents", agent), 0)
	writeN(t, filepath.Join(work, "homes", "sessions", session, "s"), 3000)
	writeN(t, filepath.Join(state, "homes-made", session), 0)
	planted := filepath.Join(work, "homes", "agents", "made-by-hand", "f")
	writeN(t, planted, 2000)
	writeN(t, filepath.Join(work, "stray", "g"), 2000)
	writeN(t, filepath.Join(state, "logs", "runner.log"), 4000)
	// A link in place of a folder of the copies' own is one unrecorded
	// name, and nothing it points at is listed or measured.
	outside := filepath.Join(t.TempDir(), "shared")
	writeN(t, filepath.Join(outside, ws, "big"), 1<<20)
	if err := os.Symlink(outside, filepath.Join(copies, ".discard")); err != nil {
		t.Fatal(err)
	}

	rep := r.measureStorage(time.Now())
	r.disk.fill(rep, r.readDisk(), t.Logf)
	if c := kindOf(t, rep, queue.StorageCopies); count(c) != 1 || c.Bytes <= 0 {
		t.Errorf("copies %+v, want count 1 and bytes", c)
	}
	for _, k := range []string{queue.StorageCaches, queue.StorageTemps, queue.StorageStore, queue.StorageLogs} {
		if c := kindOf(t, rep, k); c.Bytes <= 0 || c.Count != nil {
			t.Errorf("%s %+v, want bytes and no count", k, c)
		}
	}
	if c := kindOf(t, rep, queue.StorageAgentHomes); count(c) != 1 || c.Bytes <= 0 {
		t.Errorf("agent homes %+v, want count 1", c)
	}
	if c := kindOf(t, rep, queue.StorageSessionHomes); count(c) != 1 || c.Bytes <= 0 {
		t.Errorf("session homes %+v, want count 1", c)
	}
	// The copy with no record, the planted home, the stray folder and the
	// link, which counts as itself only.
	if c := kindOf(t, rep, queue.StorageUnrecorded); count(c) != 4 || c.Bytes <= 0 || c.Bytes >= 1<<20 {
		t.Errorf("unrecorded %+v, want count 4 and nothing behind the link", c)
	}
	var sum int64
	for _, k := range rep.Kinds {
		sum += k.Bytes
	}
	if rep.Bytes < sum {
		t.Errorf("bytes %d is less than its kinds' %d", rep.Bytes, sum)
	}
	if !rep.Low || rep.DiskFree != 1 || rep.DiskTotal <= 0 || rep.State != queue.DiskFull || rep.Taking == nil || *rep.Taking {
		t.Errorf("disk: free %d total %d low %v state %q, want the test's free, the disk's total, low and full, taking no turns", rep.DiskFree, rep.DiskTotal, rep.Low, rep.State)
	}
	if _, err := os.Stat(planted); err != nil {
		t.Errorf("the planted folder: %v", err)
	}
	if len(rep.Kinds) != len(queue.StorageKinds) {
		t.Errorf("%d kinds, want %d", len(rep.Kinds), len(queue.StorageKinds))
	}
}

// A walk measures again only what a job touched since the last one, what is
// new, and what a running job holds; what nobody touched keeps its size
// until storageMaxAge.
func TestStorageWalksOnlyWhatAJobTouched(t *testing.T) {
	r, root := storageRunner(t)
	copies := filepath.Join(root, "work", "copies")
	a, b := "ws_aaaaaaaaaaaaaaaa", "ws_bbbbbbbbbbbbbbbb"
	for _, ws := range []string{a, b} {
		writeN(t, filepath.Join(copies, ws, "f"), 4096)
		writeRecord(t, copies, ws, "")
	}
	now := time.Now()
	first := kindOf(t, r.measureStorage(now), queue.StorageCopies).Bytes

	// Both grow; only a's job ends.
	writeN(t, filepath.Join(copies, a, "g"), 1<<20)
	writeN(t, filepath.Join(copies, b, "g"), 1<<20)
	r.meter.jobBegan(copyTouch(t, a))
	r.meter.jobEnded(copyTouch(t, a))
	second := kindOf(t, r.measureStorage(now.Add(time.Second)), queue.StorageCopies).Bytes
	if second-first < 1<<20 || second-first >= 2<<20 {
		t.Errorf("after a's job: grew %d, want a's new MB only", second-first)
	}
	// Nothing touched: kept.
	if again := kindOf(t, r.measureStorage(now.Add(2*time.Second)), queue.StorageCopies).Bytes; again != second {
		t.Errorf("a walk with nothing touched: %d, want %d kept", again, second)
	}
	// A running job's parts are measured on every walk.
	r.meter.jobBegan(copyTouch(t, b))
	running := kindOf(t, r.measureStorage(now.Add(3*time.Second)), queue.StorageCopies).Bytes
	if running-second < 1<<20 {
		t.Errorf("while b's job runs: grew %d, want b's new MB", running-second)
	}
	r.meter.jobEnded(copyTouch(t, b))
	// Past storageMaxAge everything is measured again.
	writeN(t, filepath.Join(copies, a, "h"), 1<<20)
	if late := kindOf(t, r.measureStorage(now.Add(storageMaxAge+time.Hour)), queue.StorageCopies).Bytes; late-running < 1<<20 {
		t.Errorf("past the max age: grew %d, want a's new MB", late-running)
	}
	// A closed copy leaves the report.
	if err := os.RemoveAll(filepath.Join(copies, a)); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(copies, ".isolation", a)); err != nil {
		t.Fatal(err)
	}
	if c := kindOf(t, r.measureStorage(now.Add(storageMaxAge+2*time.Hour)), queue.StorageCopies); count(c) != 1 {
		t.Errorf("after a's close: copies %+v, want count 1", c)
	}
}

func TestStorageFileJobTouchesWorkspace(t *testing.T) {
	r, root := storageRunner(t)
	copies := filepath.Join(root, "work", "copies")
	ws := "ws_cccccccccccccccc"
	writeN(t, filepath.Join(copies, ws, "f"), 4096)
	writeRecord(t, copies, ws, "")
	now := time.Now()
	first := kindOf(t, r.measureStorage(now), queue.StorageCopies).Bytes

	writeN(t, filepath.Join(copies, ".files", ws, "ses_1", "shot.png"), 1<<20)
	tr := touchOf(queue.Job{Kind: queue.KindFile, Spec: queue.Spec{FileWorkspace: ids.WorkspaceID(ws)}})
	r.meter.jobBegan(tr)
	r.meter.jobEnded(tr)
	after := kindOf(t, r.measureStorage(now.Add(time.Second)), queue.StorageCopies).Bytes
	if after-first < 1<<20 {
		t.Errorf("after file job: copies grew %d, want uploaded MB measured", after-first)
	}
}

// The runner's own folder of turns' temp folders, with only its owner file
// in it, is no copy's temps: with no turn, the report counts 0 bytes there
// (found 2026-12-21: the owner file's block showed as 4096 bytes of temps
// after the last copy closed). A turn's folder in it still counts.
func TestStorageTempsLeaveTheRunnersOwnFile(t *testing.T) {
	r, _ := storageRunner(t)
	dir := r.cfg.Engine.TurnTemps()
	if _, err := os.Lstat(filepath.Join(dir, ".owner")); err != nil {
		t.Fatalf("the runner's folder %s has no owner file: %v", dir, err)
	}
	if c := kindOf(t, r.measureStorage(time.Now()), queue.StorageTemps); c.Bytes != 0 {
		t.Errorf("temps with no turn: %d bytes, want 0", c.Bytes)
	}
	writeN(t, filepath.Join(dir, "0badc0de", "y"), 5000)
	if c := kindOf(t, r.measureStorage(time.Now()), queue.StorageTemps); c.Bytes < 5000 {
		t.Errorf("temps %+v, want the turn's temp folder counted", c)
	}
}
