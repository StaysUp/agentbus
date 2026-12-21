package runner

// The storage section of the runner's report (DESIGN_packages 16.12 part 5,
// 0.7.1 R2): what the runner's own folder holds, by kind, and the free space
// on its disk. The runner measures and reports; control only reads it. It is
// a report only: nothing here removes or refuses anything, and the low mark
// is a mark for the person (his decision 2026-12-17).
//
// Keeping it cheap. A copy can hold hundreds of thousands of files, so a
// walk of every copy on every report would cost seconds a minute on a busy
// machine. So:
//
//   - The walk runs on a loop of its own, never in a beat: a beat sends the
//     last walk's figures (caps), whatever the walk costs.
//   - Each top-level part (a copy, its record, cache and temps, a home, the
//     blob cache, the logs) keeps the size its last walk found. A walk
//     measures a part again only when a job that names it (its workspace,
//     session or agent) ran since, when it is new, or when its size is
//     older than storageMaxAge. A part whose job is still running is
//     measured on every walk. An idle machine's walk reads a few folders
//     and stats the store, nothing more.
//   - A walk stays on the runner folder's own filesystem, as du -x does: an
//     overlay copy's mount is not walked, and its layers in the record are
//     counted once.
//
// Measured: see the change's report (runner.storage log line, took= and
// files=).

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/staysup/agentbus/clock"
	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// Storage is the runner's own folder, which the runner sizes and reports.
// Its copies are in Config.Workdir and its homes where the engine keeps
// them (run.Engine.HomeFolders), all inside Work.
type Storage struct {
	// State is the runner's state folder, and Work its work folder.
	State, Work string
	// Store is the runner's record, a file in State; its -wal and -shm
	// files beside it count with it. BlobCache and Logs are folders in
	// State.
	Store, BlobCache, Logs string
	// TestFree, when set, is the free space reported for the disk, in
	// bytes, in place of the disk's own (AGENTBUS_TEST_DISK_FREE): a test of
	// the low mark needs no full disk. Tests only.
	TestFree *int64
}

// storageMaxAge is how old a part's size may grow before a walk measures it
// again though no job named it: what changed it outside a job is seen
// within this.
const storageMaxAge = 30 * time.Minute

// stateName is the name every part of the state folder is touched by: any
// job may add to the blob cache, the logs and the rest of the state.
const stateName = "\x00state"

// meter is the storage walk's state. sizes is the walk loop's own; busy and
// dirty are marked by jobs, under mu.
type meter struct {
	mu    sync.Mutex
	busy  map[string]int  // names a running job holds
	dirty map[string]bool // names a job that ended held, since the last walk
	kick  chan struct{}

	sizes map[string]sized // by path, the walk loop's own
}

// sized is a part's size and when it was measured.
type sized struct {
	bytes, files int64
	at           time.Time
}

// touchNames are the names of the parts a job may change: its workspace's
// copy, record, cache and temps, its session's home, its agent's home, and
// the state folder.
func touchNames(job queue.Job) []string {
	names := []string{stateName}
	for _, n := range []string{string(job.Spec.Workspace), job.Session, string(job.Spec.AgentID)} {
		if n != "" {
			names = append(names, n)
		}
	}
	if job.Workspace != nil && job.Workspace.Space != "" {
		names = append(names, job.Workspace.Space)
	}
	return names
}

// jobBegan marks names held by a running job: each walk measures them
// until the job ends.
func (m *meter) jobBegan(names []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busy == nil {
		m.busy = map[string]int{}
	}
	for _, n := range names {
		m.busy[n]++
	}
}

// jobEnded lets go of names, marks them for the next walk, and asks for a
// walk now, so a close or a turn shows in the report without waiting for
// the next interval.
func (m *meter) jobEnded(names []string) {
	m.mu.Lock()
	if m.dirty == nil {
		m.dirty = map[string]bool{}
	}
	for _, n := range names {
		if m.busy[n]--; m.busy[n] <= 0 {
			delete(m.busy, n)
		}
		m.dirty[n] = true
	}
	m.mu.Unlock()
	m.walkNow()
}

// walkNow asks the walk loop to walk at once. One asked already is not
// asked twice.
func (m *meter) walkNow() {
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

// storageLoop walks the runner's folder at start, when a job ended, and
// once a probe interval, until ctx ends. Each walk whose figures differ
// from the last is sent with the report at once.
func (r *Runner) storageLoop(ctx context.Context) {
	if r.cfg.Storage == nil {
		return
	}
	r.every(ctx, r.meter.kick, func() {
		rep := r.measureStorage(time.Now())
		r.probeMu.Lock()
		r.storage = rep
		r.probeMu.Unlock()
		r.beat(ctx)
	})
}

// measureStorage walks the runner's folder as the meter's rules say and
// answers what it holds.
func (r *Runner) measureStorage(now time.Time) *queue.StorageReport {
	s, m := r.cfg.Storage, &r.meter
	began := clock.Now()
	m.mu.Lock()
	dirty, busy := m.dirty, maps.Clone(m.busy)
	m.dirty = nil
	m.mu.Unlock()
	if m.sizes == nil {
		m.sizes = map[string]sized{}
	}
	var dev uint64
	if fi, err := os.Lstat(s.Work); err == nil {
		dev = devOf(fi)
	}
	var walked, files int64
	seen := map[string]bool{}
	// size is the bytes of the part at path, which names touch: kept, or
	// measured again.
	size := func(path string, names ...string) int64 {
		seen[path] = true
		c, ok := m.sizes[path]
		again := !ok || now.Sub(c.at) >= storageMaxAge
		for _, n := range names {
			again = again || dirty[n] || busy[n] > 0
		}
		if again {
			c.bytes, c.files = diskBytes(path, dev)
			c.at = now
			m.sizes[path] = c
			walked++
			files += c.files
		}
		return c.bytes
	}
	rows := map[string]*queue.StorageKind{}
	for _, k := range queue.StorageKinds {
		rows[k] = &queue.StorageKind{Kind: k}
	}
	counted := func(k string) {
		n := 0
		rows[k].Count = &n
	}
	counted(queue.StorageCopies)
	counted(queue.StorageAgentHomes)
	counted(queue.StorageSessionHomes)
	counted(queue.StorageUnrecorded)
	add := func(k string, b int64, count bool) {
		rows[k].Bytes += b
		if count {
			*rows[k].Count++
		}
	}
	var total int64

	// The state folder: the store by its files, the blob cache and the
	// logs, and the rest of it in the whole only.
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if fi, err := os.Lstat(s.Store + suffix); err == nil {
			add(queue.StorageStore, blocksOf(fi), false)
		}
	}
	total += rows[queue.StorageStore].Bytes
	if ents, err := os.ReadDir(s.State); err == nil {
		for _, e := range ents {
			p := filepath.Join(s.State, e.Name())
			switch {
			case p == s.Store || p == s.Store+"-wal" || p == s.Store+"-shm":
			case p == s.BlobCache:
				b := size(p, stateName)
				add(queue.StorageBlobCache, b, false)
				total += b
			case p == s.Logs:
				b := size(p, stateName)
				add(queue.StorageLogs, b, false)
				total += b
			default:
				total += size(p, stateName)
			}
		}
	}

	// The work folder: the copies, the homes, and what nobody made.
	unrecorded := func(path string, names ...string) {
		b := size(path, names...)
		add(queue.StorageUnrecorded, b, true)
		total += b
	}
	sessions, agents := "", ""
	if r.cfg.Engine != nil {
		sessions, agents = r.cfg.Engine.HomeFolders()
	}
	homes := func(dir string, agent bool) {
		kind := queue.StorageSessionHomes
		if agent {
			kind = queue.StorageAgentHomes
		}
		ents, _ := os.ReadDir(dir)
		for _, e := range ents {
			p := filepath.Join(dir, e.Name())
			if !e.IsDir() || !r.cfg.Engine.HomeMade(e.Name(), agent) {
				unrecorded(p, e.Name())
				continue
			}
			b := size(p, e.Name())
			add(kind, b, true)
			total += b
		}
	}
	ents, _ := os.ReadDir(s.Work)
	for _, e := range ents {
		p := filepath.Join(s.Work, e.Name())
		switch {
		case p == r.cfg.Workdir && e.IsDir():
			total += r.measureCopies(rows, size, unrecorded)
		case e.IsDir() && (p == filepath.Dir(sessions) || p == filepath.Dir(agents)):
			subs, _ := os.ReadDir(p)
			for _, sub := range subs {
				sp := filepath.Join(p, sub.Name())
				switch {
				case sp == sessions && sub.IsDir():
					homes(sp, false)
				case sp == agents && sub.IsDir():
					homes(sp, true)
				default:
					unrecorded(sp)
				}
			}
		default:
			unrecorded(p)
		}
	}
	for p := range m.sizes {
		if !seen[p] {
			delete(m.sizes, p)
		}
	}

	rep := &queue.StorageReport{MeasuredAt: now.UTC(), Bytes: total}
	for _, k := range queue.StorageKinds {
		rep.Kinds = append(rep.Kinds, *rows[k])
	}
	if free, all, err := diskOf(s.State); err == nil {
		if s.TestFree != nil {
			free = *s.TestFree
		}
		rep.DiskFree, rep.DiskTotal = free, all
		rep.Low = free < store.LowDiskBytes
	}
	if walked > 0 {
		r.cfg.Logf("runner.storage walked=%d files=%d took=%s bytes=%d", walked, files, clock.Since(began).Round(time.Millisecond), total)
	}
	return rep
}

// measureCopies adds what the copies folder holds to rows, and answers its
// bytes. A copy counts by its record: a part of a space with no record is
// unrecorded, as is any name the isolation package did not make.
func (r *Runner) measureCopies(rows map[string]*queue.StorageKind, size func(string, ...string) int64, unrecorded func(string, ...string)) int64 {
	var total int64
	for _, p := range isolation.Parts(r.cfg.Workdir) {
		if !p.Recorded {
			unrecorded(p.Path, p.ID)
			continue
		}
		b := size(p.Path, p.ID)
		total += b
		switch p.Kind {
		case isolation.PartCache:
			rows[queue.StorageCaches].Bytes += b
		case isolation.PartTemp:
			rows[queue.StorageTemps].Bytes += b
		case isolation.PartRecord:
			rows[queue.StorageCopies].Bytes += b
			*rows[queue.StorageCopies].Count++
		default:
			rows[queue.StorageCopies].Bytes += b
		}
	}
	return total
}

// diskBytes is the bytes path takes on disk, as blocks allocated, and how
// many names it holds. It follows no link and does not leave the filesystem
// dev: an overlay copy's mount is its record's layers, counted there. A name
// that cannot be read counts as nothing.
func diskBytes(path string, dev uint64) (bytes, files int64) {
	fi, err := os.Lstat(path)
	if err != nil || (dev != 0 && devOf(fi) != dev) {
		return 0, 0
	}
	if !fi.IsDir() {
		return blocksOf(fi), 1
	}
	_ = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() && p != path {
				return fs.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if d.IsDir() && dev != 0 && devOf(info) != dev {
			return fs.SkipDir
		}
		bytes += blocksOf(info)
		files++
		return nil
	})
	return bytes, files
}

// blocksOf is the bytes fi takes on disk: its blocks of 512 bytes, as
// stat(2) counts them on Linux and macOS.
func blocksOf(fi fs.FileInfo) int64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return int64(st.Blocks) * 512
	}
	return fi.Size()
}

// devOf is the filesystem fi is on.
func devOf(fi fs.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Dev)
	}
	return 0
}

// diskOf is the free bytes the runner's user may use, and the total bytes,
// of the disk that holds folder.
func diskOf(folder string) (free, total int64, err error) {
	var st unix.Statfs_t
	if err := unix.Statfs(folder, &st); err != nil {
		return 0, 0, errors.New("the disk's free space could not be read")
	}
	return int64(st.Bavail) * int64(st.Bsize), int64(st.Blocks) * int64(st.Bsize), nil
}
