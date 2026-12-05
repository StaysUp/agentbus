package isolation

// The overlay backend: a session's copy is an overlayfs mount, a read-only
// snapshot of the person's folder below and an empty folder of its own above
// (the upper layer) that takes every write.
//
// Everything is the session's own, under its record:
//
//	.isolation/<id>/l/          the snapshot: a copy of the person's folder as
//	                            it was when the session began (a reflink per
//	                            file where the disk has them)
//	.isolation/<id>/lower.json  the snapshot's files, as a tree (lowerRec)
//	.isolation/<id>/u, <id>/w   the upper layer and overlay's work folder
//
// The person's live folder is never the lower layer: a write there would
// change the copy. Nothing is shared with another session, so closing one
// removes all it made and touches no other.
//
// A checkpoint walks the upper layer only: every change since the copy was
// made is there, a removed file as a whiteout. It is the snapshot's tree
// with those paths edited, so it writes only the trees of the folders on
// them, and no file of the snapshot is read. Only a file the repo rules call
// the work is laid over it (workIn), and the snapshot's own record holds
// those files only (scan), as the copy backend's does. Its record is as the
// copy backend keeps it, so Diff and Apply are the same code. Nothing is
// unmounted at a checkpoint, so a process the agent left running cannot stop
// one.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/staysup/agentbus/workspace"
)

// MethodOverlay is how an overlay space's copy was made.
const MethodOverlay = "overlay"

// overlayBackend makes each copy an overlay mount. It needs a runner that
// can mount: root, or CAP_SYS_ADMIN. Open answers Unavailable, with why,
// where it cannot, and For falls back to copy.
type overlayBackend struct{}

func (overlayBackend) Name() string { return Overlay }

// lowerRec is the snapshot's record: its files as the Base sees them, .git
// left out, as a tree in the space's trees.
type lowerRec struct {
	Tree  treeState `json:"tree"`
	Files int       `json:"files"`
}

func storeDir(workdir string) string { return filepath.Join(workdir, stateFolder) }
func (s *Space) lowerDir() string    { return filepath.Join(s.state(), "l") }

func (overlayBackend) Open(r Request) (*Space, error) {
	if r.Snapshot != nil {
		if err := checkOpen(r); err != nil {
			return nil, err
		}
	} else if err := checkFolder(r); err != nil {
		return nil, err
	}
	if s, err := Load(r.Workdir, filepath.Join(r.Workdir, r.ID)); err == nil {
		// A retry of the job that made it, perhaps after a restart that
		// took the mount away.
		if s.Backend == Overlay {
			if err := mountSpace(s); err != nil {
				return nil, err
			}
		}
		return s, nil
	} else if errors.Is(err, ErrOldGit) {
		return nil, err // a copy of its own, never moved aside for a new one
	}
	if why := overlayWhy(r.Workdir); why != "" {
		return nil, &Unavailable{Overlay, why}
	}
	s := &Space{ID: r.ID, Backend: Overlay, Ref: r.Ref, Root: filepath.Join(r.Workdir, r.ID),
		Workdir: r.Workdir, Method: MethodOverlay, NoGitBelow: true, stop: ctxOf(r)}
	s.Dir = s.Root
	if r.Snapshot != nil {
		s.Snapshot, s.Opaque = r.Snapshot.ID, topmost(append([]string(nil), r.Snapshot.Opaque...))
	}
	// What a failed attempt or a failed close left, with no record, is this
	// job's own: it is moved aside, never used (remove.go).
	if err := unmountAll(s.Root); err != nil {
		return nil, err
	}
	if err := retire(s); err != nil {
		return nil, err
	}
	rootMode := fs.FileMode(0o755)
	if r.Snapshot == nil {
		rootInfo, err := os.Stat(r.Folder)
		if err != nil {
			return nil, err
		}
		rootMode = rootInfo.Mode()
	}
	fail := func(err error) (*Space, error) {
		overlayBackend{}.Close(s)
		return nil, err
	}
	if err := os.MkdirAll(s.state(), 0o700); err != nil {
		return fail(err)
	}
	if r.Snapshot != nil {
		if err := lowerFromSnapshot(ctxOf(r), s, r.Snapshot); err != nil {
			return fail(err)
		}
	} else if err := snapshot(ctxOf(r), s, filepath.Clean(r.Folder), s.readNow()); err != nil {
		return fail(err)
	}
	// The upper layer's own folder is the copy's top folder: it has the
	// person's folder's mode.
	up := filepath.Join(s.state(), "u")
	if err := os.Mkdir(up, rootMode.Perm()); err != nil {
		return fail(err)
	}
	if err := os.Chmod(up, rootMode.Perm()); err != nil {
		return fail(err)
	}
	if err := os.Mkdir(filepath.Join(s.state(), "w"), 0o700); err != nil {
		return fail(err)
	}
	if err := mountSpace(s); err != nil {
		return fail(err)
	}
	if _, err := checkpoint(s, Base, overlayBackend{}); err != nil {
		return fail(err)
	}
	// The record last, once the copy is mounted and its Base taken (remove.go).
	if err := s.record(); err != nil {
		return fail(err)
	}
	return s, nil
}

// snapshot copies the person's folder into s's lower layer, a reflink per
// file where the disk has them, and records it. Its record is read from the
// copy, so it says what the layer holds, whatever changed in the folder
// meanwhile: the files that are the work (scan), as the copy backend's Base
// holds them. As on the copy backend, the top gets a repo of its own in place
// of the person's .git (standalone.go), and below the top no .git is kept
// (nestedgit.go).
func snapshot(ctx context.Context, s *Space, source string, start time.Time) error {
	dir := s.lowerDir()
	_, opaque, err := copyTree(ctx, source, dir)
	if err != nil {
		return err
	}
	s.Opaque = opaque
	// A worktree's or a submodule's repo, read from the person's folder before
	// its .git file goes (gitwork.go).
	if err := saveFolderGit(source, s.folderGitDir("")); err != nil {
		return err
	}
	if err := leaveOutNestedGit(ctx, source, dir, nil, s.nestedGitDir); err != nil {
		return err
	}
	if err := standaloneGit(ctx, source, dir, s.gitScratch()); err != nil {
		return err
	}
	// The rules run from the copy's top, which is made when the copy is mounted.
	if err := os.MkdirAll(s.Root, 0o755); err != nil {
		return err
	}
	files, err := scan(ctx, s, dir, baseHasher(ctx, start, s.objectDir()))
	if err != nil {
		return err
	}
	t := s.trees()
	st, n, err := t.fromSnapshot(nil, nil, files)
	if err != nil {
		return err
	}
	if err := t.flush(); err != nil {
		return err
	}
	b, _ := json.Marshal(lowerRec{Tree: st, Files: n})
	return writeFileAtomic(filepath.Join(s.state(), "lower.json"), b)
}

// lowerFromSnapshot writes the files of snap as s's lower layer, and
// records them: each with its blob's hash, so the Base is snap.
func lowerFromSnapshot(ctx context.Context, s *Space, snap *Snapshot) error {
	files, err := materialise(ctx, snap, s.lowerDir(), 0o755)
	if err != nil {
		return err
	}
	// The snapshot's .git is the person's: the copy's own repo is built
	// from it (standalone.go).
	if err := standaloneGit(ctx, s.lowerDir(), s.lowerDir(), s.gitScratch()); err != nil {
		return err
	}
	t := s.trees()
	st, n, err := t.fromSnapshot(nil, nil, files)
	if err != nil {
		return err
	}
	if id, ok, err := t.contentOf(st.Root, nil); err != nil || !ok || id != snap.ID {
		return ErrSnapshot
	}
	if err := t.flush(); err != nil {
		return err
	}
	b, _ := json.Marshal(lowerRec{Tree: st, Files: n})
	return writeFileAtomic(filepath.Join(s.state(), "lower.json"), b)
}

// readLower is s's snapshot record.
func readLower(s *Space) (*lowerRec, error) {
	b, err := os.ReadFile(filepath.Join(s.state(), "lower.json"))
	if err != nil {
		return nil, errors.New("isolation: the copy's snapshot could not be read")
	}
	var rec lowerRec
	if err := json.Unmarshal(b, &rec); err != nil || rec.Tree.Root == "" {
		return nil, errors.New("isolation: the copy's snapshot could not be read")
	}
	return &rec, nil
}

func (b overlayBackend) Checkpoint(s *Space, name string) (Checkpoint, error) {
	// After a restart the mount is gone and the next turn needs it.
	if err := mountSpace(s); err != nil {
		return Checkpoint{}, err
	}
	return checkpoint(s, name, b)
}

func (overlayBackend) Checkpoints(s *Space) ([]Checkpoint, error) { return checkpoints(s) }
func (overlayBackend) Diff(s *Space, from, to string) (workspace.Changes, error) {
	return diff(s, from, to)
}

// RestoreTo is not built for the overlay backend yet (W3.4 follow-up: reset the
// upper layer to the checkpoint's snapshot, then remount).
func (overlayBackend) RestoreTo(s *Space, name string) error { return ErrNoRestore }

// UpdateFrom is not built for the overlay backend: it keeps no private shadow
// repo, so there is no three-way merge to run.
func (overlayBackend) UpdateInTurn(*Space, string, FolderPaths) (UpdateResult, error) {
	return UpdateResult{}, ErrNoUpdate
}

func (overlayBackend) UpdateFrom(s *Space, base string, folders FolderPaths, merge bool) (UpdateResult, error) {
	return UpdateResult{}, ErrNoUpdate
}

func (overlayBackend) Close(s *Space) error {
	if s.Root != filepath.Join(s.Workdir, s.ID) {
		return ErrOutside
	}
	if err := unmountAll(s.Root); err != nil {
		return err
	}
	// The record before any file (remove.go).
	if err := retire(s); err != nil {
		return err
	}
	return removeOldLayers(s.Workdir)
}

// oldLayers is where a build before session-owned snapshots kept layers
// that sessions shared.
const oldLayers = ".l"

// removeOldLayers removes the layers such a build left, once no space's
// record names them: a copy that build mounted as root can outlive its
// runner, and reads its files from there until its session closes.
func removeOldLayers(workdir string) error {
	dir := filepath.Join(storeDir(workdir), oldLayers)
	if _, err := os.Lstat(dir); err != nil {
		return nil
	}
	entries, _ := os.ReadDir(storeDir(workdir))
	for _, e := range entries {
		if !e.IsDir() || !spaceName.MatchString(e.Name()) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(storeDir(workdir), e.Name(), "space.json"))
		if err != nil {
			continue
		}
		var old struct {
			Layers []int `json:"layers"`
		}
		if json.Unmarshal(b, &old) == nil && len(old.Layers) > 0 {
			return nil
		}
	}
	return removeAll(dir)
}

// take is the copy's files: the Base is the snapshot's own tree, and a
// later checkpoint is that tree with each path the upper layer holds laid
// over it. Of a copy of the person's folder, a file of the upper layer is laid
// over it only when it is the work (workIn); one that is not only hides what
// the snapshot held at its path.
func (overlayBackend) take(s *Space, t *trees, prev *treeState, save workspace.Hasher) (treeState, int, error) {
	rec, err := readLower(s)
	if err != nil {
		return treeState{}, 0, err
	}
	if prev == nil {
		return rec.Tree, rec.Files, nil
	}
	taken := time.Now().UnixNano()
	type upperEntry struct {
		rel, p string
		d      fs.DirEntry
	}
	var entries []upperEntry
	var files []string
	upper := filepath.Join(s.state(), "u")
	leave := workspace.LeaveOf(s.Opaque)
	err = filepath.WalkDir(upper, func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && p != upper {
			return nil // gone during the walk
		}
		if err != nil {
			// A folder of the layer that cannot be listed would leave the
			// snapshot's files, or none, where the turn's are.
			if p == upper {
				return err
			}
			return errNotRead
		}
		rel, _ := filepath.Rel(upper, p)
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if isDotGit(d.Name()) || leave[rel] {
			// A .git, at any depth, is no file of the work (nestedgit.go): a
			// turn's git init or an edit to a repo's hooks is never recorded.
			// An opaque folder is never touched, whatever a turn put there
			// (Space.Opaque).
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		entries = append(entries, upperEntry{rel, p, d})
		if isFile(d.Type()) {
			files = append(files, rel)
		}
		return nil
	})
	if err != nil {
		return treeState{}, 0, err
	}
	work, err := s.workIn(t, prev, files)
	if err != nil {
		return treeState{}, 0, err
	}
	ed := t.edit(rec.Tree.Root, rec.Files)
	lay := func(e upperEntry) error {
		rel, p, d := e.rel, e.p, e.d
		if isFile(d.Type()) && work != nil && !work[rel] {
			// Not the work: it only hides what the snapshot held at its path,
			// a folder it replaced.
			return ed.remove(rel)
		}
		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil // gone during the walk
		}
		if err != nil {
			return errNotRead
		}
		mode := info.Mode()
		switch {
		case d.IsDir():
			// A folder made over a removed one hides all the snapshot held
			// there; any folder hides a file of that name.
			if opaque(p) {
				return ed.remove(rel)
			}
			return ed.removeFile(rel)
		case mode.IsRegular() || mode&fs.ModeSymlink != 0:
			f := workspace.File{Size: info.Size(), Mode: mode, ModTime: info.ModTime().UnixNano()}
			if old, ok := t.lookup(prev.Root, rel); ok && workspace.Keeps(old, info, prev.Taken) {
				f.Hash = old.Hash
			} else {
				h, err := save(rel, p, info)
				if err != nil {
					return err // a stop, or a file that could not be read
				}
				f.Hash = h
			}
			return ed.set(rel, f)
		default:
			// A whiteout (a removed file or folder), or a device, a socket
			// or a pipe the turn made: either hides what the snapshot held
			// there, and neither is a file of the work.
			return ed.remove(rel)
		}
	}
	for _, e := range entries {
		if err := lay(e); err != nil {
			return treeState{}, 0, err
		}
	}
	root, n := ed.finish()
	return treeState{Root: root, Taken: taken, Truncated: rec.Tree.Truncated}, n, nil
}

// isFile says whether a directory entry of this type is a file of the work's
// kind: a regular file or a symbolic link.
func isFile(kind fs.FileMode) bool { return kind.IsRegular() || kind&fs.ModeSymlink != 0 }

// workIn says which of files, paths of the upper layer, are the work of the
// copy now, and nil when all are: a copy made from a snapshot has no repo, as
// the copy backend's has none. A file the previous checkpoint holds stays
// held, as walkTree holds it, so it is the work without a question. The rest
// are put to the repos that own them as a copy backend's checkpoint puts its
// files (gitwork.go), by the one walk, which holds every path the previous
// checkpoint holds, as a folder to enter, whether or not the turn wrote it; a
// turn that wrote nothing new asks git nothing.
func (s *Space) workIn(t *trees, prev *treeState, files []string) (map[string]bool, error) {
	if s.Snapshot != "" {
		return nil, nil
	}
	work, asked := map[string]bool{}, map[string]bool{}
	for _, rel := range files {
		if _, ok := t.lookup(prev.Root, rel); ok {
			work[rel] = true
		} else {
			asked[rel] = true
		}
	}
	if len(asked) == 0 {
		return work, nil
	}
	held := map[string]bool{}
	if err := t.walk(prev.Root, "", func(rel string, _ workspace.File) { held[rel] = true }); err != nil {
		return nil, err
	}
	ctx := s.stopCtx()
	w, err := s.copyWork(ctx)
	if err != nil {
		return nil, err
	}
	defer w.close()
	listed, _, _, err := walkTree(ctx, s.Dir, w, held, asked, s.leaveIn(""))
	if err != nil {
		return nil, err
	}
	for rel := range listed {
		work[rel] = true
	}
	return work, nil
}

// learn reads rel's Base content from the snapshot: it never changes, so it
// is always there.
func (overlayBackend) learn(s *Space, rel string, f workspace.File) (string, bool, bool) {
	return learnFrom(filepath.Join(s.lowerDir(), filepath.FromSlash(rel)), f, s.objectDir())
}

// opaque says whether the upper folder p hides what the snapshot holds
// there. Every mount takes userxattr (overlayOptions), so the mark is under
// user., whether the runner is root or in a user namespace.
func opaque(p string) bool {
	b := make([]byte, 4)
	n, err := unix.Lgetxattr(p, "user.overlay.opaque", b)
	return err == nil && n == 1 && b[0] == 'y'
}

func remount(s *Space) error { return mountSpace(s) }

// mountMu makes the check and the mount in mountSpace one step: two jobs
// of one session, such as two reviews after a restart, would otherwise
// both mount its layers, and the second mount of an upper layer in use
// fails.
var mountMu sync.Mutex

// mountSpace mounts s's snapshot and upper layer at s.Root, unless they are.
// Paths are relative to the store, so the options stay short.
func mountSpace(s *Space) error {
	mountMu.Lock()
	defer mountMu.Unlock()
	if mounted(s.Root) {
		return nil
	}
	if _, err := os.Stat(s.lowerDir()); err != nil {
		return errors.New("isolation: the copy's snapshot is missing")
	}
	if err := os.MkdirAll(s.Root, 0o755); err != nil {
		return err
	}
	opts := "lowerdir=" + s.ID + "/l,upperdir=" + s.ID + "/u,workdir=" + s.ID + "/w," + overlayOptions
	return mountIn(storeDir(s.Workdir), s.Root, opts)
}

// overlayOptions keep the upper layer plain: a renamed folder is copied, not
// redirected, and a changed file is copied whole, so the upper layer alone
// says what changed. userxattr keeps overlay's own marks (an opaque folder)
// under user., which a mount in a user namespace needs, so a root mount
// takes it too: one name to read. redirect_dir=nofollow makes no redirect
// and follows none; off conflicts with userxattr, since a kernel may build
// off as follow.
const overlayOptions = "userxattr,redirect_dir=nofollow,index=off,metacopy=off"

// mountIn mounts an overlay at target with opts, whose paths are relative
// to dir. The working folder is the thread's own (CLONE_FS), and the thread
// is never given back: it ends with the goroutine, so no other code runs in
// dir.
func mountIn(dir, target, opts string) error {
	errc := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		if err := unix.Unshare(unix.CLONE_FS); err != nil {
			errc <- err
			return
		}
		if err := unix.Chdir(dir); err != nil {
			errc <- err
			return
		}
		errc <- unix.Mount("overlay", target, "overlay", 0, opts)
	}()
	return <-errc
}

// mounted says whether p is an overlay mount.
func mounted(p string) bool {
	var st unix.Statfs_t
	if unix.Statfs(p, &st) != nil || st.Type != unix.OVERLAYFS_SUPER_MAGIC {
		return false
	}
	var a, b unix.Stat_t
	return unix.Lstat(p, &a) == nil && unix.Lstat(filepath.Dir(p), &b) == nil && a.Dev != b.Dev
}

// unmountAll unmounts p until no overlay is mounted there. A mount still in
// use, by a process a turn left running, is detached: it goes once that
// process lets go of it.
func unmountAll(p string) error {
	for i := 0; i < 8 && mounted(p); i++ {
		if err := unix.Unmount(p, 0); err == unix.EBUSY {
			if err := unix.Unmount(p, unix.MNT_DETACH); err != nil {
				return err
			}
		} else if err != nil && err != unix.EINVAL {
			return err
		}
	}
	if mounted(p) {
		return errors.New("isolation: the copy could not be unmounted")
	}
	return nil
}

// Unmount unmounts every overlay mounted under workdir, and answers how
// many. A service calls it when it stops, so a runner that ends leaves no
// mount behind, and when it starts, for what one that did not stop cleanly
// left. Each session's files stay: its next turn mounts its copy again.
func Unmount(workdir string) (int, error) {
	real, err := filepath.EvalSymlinks(workdir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	points, err := overlayMounts()
	if err != nil {
		return 0, err
	}
	probe := filepath.Join(storeDir(real), ".probe", "m")
	n, seen := 0, map[string]bool{}
	var first error
	for _, p := range points {
		if seen[p] || !(p == probe || (filepath.Dir(p) == real && spaceName.MatchString(filepath.Base(p)))) {
			continue
		}
		seen[p] = true
		if err := unmountAll(p); err != nil {
			if first == nil {
				first = fmt.Errorf("isolation: %s could not be unmounted: %w", p, err)
			}
			continue
		}
		// overlayfs makes its workdir's work folder with mode 000; once
		// unmounted it is opened up, so the person's rm -rf of the data
		// folder can go through it. The next mount uses it as it is.
		if p != probe {
			_ = os.Chmod(filepath.Join(stateDir(real, filepath.Base(p)), "w", "work"), 0o700)
		}
		n++
	}
	return n, first
}

// overlayMounts are the mount points of this process's overlay mounts,
// from /proc/self/mountinfo.
func overlayMounts() ([]string, error) {
	b, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		// id parent major:minor root point options [optional...] - type source super
		pre, post, ok := strings.Cut(line, " - ")
		f, g := strings.Fields(pre), strings.Fields(post)
		if !ok || len(f) < 5 || len(g) < 1 || g[0] != "overlay" {
			continue
		}
		out = append(out, unescapeMount(f[4]))
	}
	return out, nil
}

// unescapeMount undoes mountinfo's octal escapes (\040 for a space).
func unescapeMount(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) && isOctal(s[i+1]) && isOctal(s[i+2]) && isOctal(s[i+3]) {
			b.WriteByte((s[i+1]-'0')<<6 | (s[i+2]-'0')<<3 | (s[i+3] - '0'))
			i += 3
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func isOctal(c byte) bool { return c >= '0' && c <= '7' }

// probes caches, per workdir, why an overlay cannot be mounted there ("":
// it can).
var probes sync.Map

// noNamespace is why this runner runs outside a user namespace of its own,
// as the service found when it started (NoNamespace); "" when it is inside
// one, is root, or never tried.
var noNamespace atomic.Value // string

// NoNamespace records why the service, not root, could not run in its own
// user and mount namespace, where it could mount overlays. An overlay's
// refusal then says it, and so does the fallback a session records.
func NoNamespace(why string) { noNamespace.Store(why) }

// OverlayWhy says why this runner cannot mount an overlay in workdir, in
// words for the person, or "" when it can.
func OverlayWhy(workdir string) string { return overlayWhy(workdir) }

// overlayWhy says why this runner cannot mount an overlay in workdir, in
// words for the person, or "" when it can. It mounts a small one to find
// out, once per workdir.
func overlayWhy(workdir string) string {
	if v, ok := probes.Load(workdir); ok {
		return v.(string)
	}
	why := probe(workdir)
	probes.Store(workdir, why)
	return why
}

func probe(workdir string) string {
	dir := filepath.Join(storeDir(workdir), ".probe")
	m := filepath.Join(dir, "m")
	_ = unmountAll(m)
	_ = removeAll(dir)
	defer func() {
		_ = unmountAll(m)
		_ = removeAll(dir)
	}()
	for _, d := range []string{"l", "u", "w", "m"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			return "the workdir cannot be written"
		}
	}
	if os.WriteFile(filepath.Join(dir, "l", "f"), []byte("f"), 0o600) != nil ||
		os.MkdirAll(filepath.Join(dir, "l", "d"), 0o700) != nil ||
		os.WriteFile(filepath.Join(dir, "l", "d", "g"), []byte("g"), 0o600) != nil {
		return "the workdir cannot be written"
	}
	err := mountIn(dir, m, "lowerdir=l,upperdir=u,workdir=w,"+overlayOptions)
	switch {
	case err == unix.EPERM:
		why := fmt.Sprintf("mounting an overlay needs root or CAP_SYS_ADMIN, and this runner runs as uid %d", os.Geteuid())
		if no, _ := noNamespace.Load().(string); no != "" {
			why += " outside a user namespace of its own: " + no
		}
		return why
	case err == unix.EACCES:
		// The kernel makes the mount's work folder with mode 0, so a runner
		// with CAP_SYS_ADMIN but not CAP_DAC_OVERRIDE is refused here.
		return fmt.Sprintf("mounting an overlay was refused access to its own folders: it needs CAP_DAC_OVERRIDE as well as CAP_SYS_ADMIN, and this runner (uid %d) lacks one", os.Geteuid())
	case err == unix.ENODEV:
		return "this kernel has no overlay filesystem"
	case err == unix.EINVAL:
		var st unix.Statfs_t
		_ = unix.Statfs(workdir, &st)
		return fmt.Sprintf("the workdir's disk (filesystem type 0x%x) cannot hold an overlay's upper layer", st.Type)
	case err != nil:
		return "mounting an overlay failed: " + err.Error()
	}
	// It mounted: a read, a write and a removal must land where they belong.
	if b, err := os.ReadFile(filepath.Join(m, "f")); err != nil || string(b) != "f" {
		return "an overlay mounted but did not show its lower layer"
	}
	if os.WriteFile(filepath.Join(m, "g"), []byte("g"), 0o600) != nil || os.Remove(filepath.Join(m, "f")) != nil {
		return "an overlay mounted but could not be written"
	}
	if _, err := os.Stat(filepath.Join(dir, "u", "g")); err != nil {
		return "an overlay mounted but its writes did not reach its upper layer"
	}
	if fi, err := os.Lstat(filepath.Join(dir, "u", "f")); err != nil || !isWhiteout(fi) {
		return "an overlay mounted but a removal did not leave a whiteout"
	}
	if os.RemoveAll(filepath.Join(m, "d")) != nil || os.Mkdir(filepath.Join(m, "d"), 0o700) != nil ||
		!opaque(filepath.Join(dir, "u", "d")) {
		return "an overlay mounted but a folder removed and made again was not marked opaque"
	}
	return ""
}

// isWhiteout: a character device 0/0, overlayfs's mark of a removed file.
func isWhiteout(fi fs.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && fi.Mode()&fs.ModeCharDevice != 0 && st.Rdev == 0
}

// scan is the files of the folder root that are the work, by the one rule the
// copy backend keeps (gitwork.go, walkTree), each by size, modification time,
// mode and what hash answers. Every .git, at any depth, is left out, as the
// copy backend leaves it out (nestedgit.go), and so is each of s's opaque
// folders.
func scan(ctx context.Context, s *Space, root string, hash workspace.Hasher) (*workspace.Snapshot, error) {
	w, err := s.workAt(ctx, root)
	if err != nil {
		return nil, err
	}
	defer w.close()
	listed, _, _, err := walkTree(ctx, root, w, nil, nil, s.leaveIn(""))
	if err != nil {
		return nil, err
	}
	files := workspace.Empty()
	for rel := range listed {
		p := filepath.Join(root, filepath.FromSlash(rel))
		info, err := os.Lstat(p)
		if err != nil {
			continue
		}
		h, err := hash(rel, p, info)
		if workspace.Stopped(err) {
			return nil, err // a stop fails the scan: no file is left out for it
		}
		if err != nil {
			continue
		}
		files.Set(rel, workspace.File{Size: info.Size(), Mode: info.Mode(), ModTime: info.ModTime().UnixNano(), Hash: h})
	}
	return files, nil
}

// unmountLeft unmounts an overlay left at p, so a copy with no record can be
// moved aside.
func unmountLeft(p string) error { return unmountAll(p) }

// overlayCleanOld cleans an overlay made before 0.6.11 (leaveOutOldGit)
// through its mount, so each removal is a whiteout over what the snapshot
// holds and nothing of either layer is changed by hand: every .git below the
// top goes, and the top's .git is replaced by a repo of the copy's own, built
// from it as the mount shows it (the turns' commits kept). The new repo is
// built first and kept in the copy's state (pending) until it is written in
// place, so a failure or a crash part way never loses both: the next call
// writes the kept one again. A repo that cannot be built is an error and the
// old one stays (ErrOldGit).
func overlayCleanOld(ctx context.Context, s *Space) error {
	if err := mountSpace(s); err != nil {
		return err
	}
	if err := leaveOutGitBelow(ctx, s.Root, s.Root, nil, s.nestedGitDir, s.oldNestedGit()); err != nil {
		return err
	}
	top := filepath.Join(s.Root, ".git")
	pending := filepath.Join(s.state(), "git-pending-top")
	if !exists(pending) {
		fi, err := os.Lstat(top)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil
		case err != nil:
			return err
		case !fi.IsDir():
			return os.Remove(top)
		}
		if err := os.MkdirAll(s.gitScratch(), 0o700); err != nil {
			return err
		}
		scratch, err := os.MkdirTemp(s.gitScratch(), "top-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(scratch)
		common := commonDir(top)
		if hasAlternates(filepath.Join(common, "objects")) {
			return errStandalone
		}
		if err := buildStandalone(ctx, s.Root, top, common, filepath.Join(scratch, ".git"), false); err != nil {
			return gitOr(ctx, errStandalone)
		}
		if err := os.Rename(scratch, pending); err != nil {
			return err
		}
	}
	// The old repo is kept, out of the work: its reflogs and stashes are not
	// carried into the new one.
	if err := keepAside(ctx, top, s.oldTopGit(s.Root)); err != nil {
		return err
	}
	// pending stays until the copy is whole: a failure, or a folder the copy
	// left out, leaves it for the next call to write again.
	if _, _, err := copyTree(context.WithValue(ctx, strictCopy{}, true), filepath.Join(pending, ".git"), top); err != nil {
		return err
	}
	// Renamed first, so a removal that stops part way is never read as a
	// whole pending repo.
	done := filepath.Join(s.gitScratch(), "done-top")
	if err := os.MkdirAll(s.gitScratch(), 0o700); err != nil {
		return err
	}
	if err := os.RemoveAll(done); err != nil {
		return err
	}
	if err := os.Rename(pending, done); err != nil {
		return err
	}
	return os.RemoveAll(done)
}
