package isolation

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/staysup/agentbus/workspace"
)

// How a copy was made, in Space.Method.
const (
	MethodClone   = "clone"   // one copy-on-write clone of the whole folder (APFS)
	MethodReflink = "reflink" // every file a copy-on-write reflink (btrfs, xfs)
	MethodCopy    = "copy"    // a plain copy of some or all files (ext4, or across disks)
	// MethodSnapshot: every file written from a snapshot's blobs, a clone
	// of each where the runner's store is on the same disk.
	MethodSnapshot = "snapshot"
)

// copyBackend copies the person's folder, whatever it is: in a git repo or
// not, a repo's top or a folder inside one. The copy holds no .git of the
// person's at any depth: its top gets a repo of its own in place of the
// person's .git, folder or file (standalone.go), so git works in the copy
// and a commit there stays there, and below the top no .git is kept
// (nestedgit.go).
type copyBackend struct{}

func (copyBackend) Name() string { return Copy }

func (copyBackend) Open(r Request) (*Space, error) {
	if r.From != nil {
		return openFork(r)
	}
	if len(r.Places) > 0 {
		return openPlaces(r)
	}
	if r.Snapshot != nil {
		return openSnapshot(r)
	}
	if err := checkFolder(r); err != nil {
		return nil, err
	}
	if s, err := Load(r.Workdir, filepath.Join(r.Workdir, r.ID)); err == nil {
		return s, nil // a retry of the job that made it
	} else if errors.Is(err, ErrOldGit) || errors.Is(err, ErrDiscardRecovery) {
		return nil, err // a copy of its own, never moved aside for a new one
	}
	// The folder's real path: a folder named through a link is copied, never
	// the link, which would point the copy into the person's folder.
	source, err := filepath.EvalSymlinks(filepath.Clean(r.Folder))
	if err != nil {
		return nil, &Refusal{"the folder is not an existing directory"}
	}
	s := &Space{ID: r.ID, Key: r.Key.String(), Backend: Copy, Ref: r.Ref, Root: filepath.Join(r.Workdir, r.ID), Workdir: r.Workdir, stop: ctxOf(r)}
	s.Dir = s.Root
	// What a failed attempt or a failed close left, with no record, is this
	// job's own: it is moved aside, never used (remove.go).
	if err := retire(s); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(r.Workdir, 0o700); err != nil {
		return nil, err
	}
	s.start = time.Now()
	s.BaseTaken = s.start.UnixNano()
	method, opaque, err := cloneTree(ctxOf(r), source, s.Root)
	if err != nil {
		retire(s)
		return nil, err
	}
	s.Method, s.Opaque = method, opaque
	// A worktree's or a submodule's repo, read from the person's folder before
	// its .git file goes (gitwork.go).
	if err := saveFolderGit(source, s.folderGitDir("")); err != nil {
		retire(s)
		return nil, err
	}
	// The repo above a folder inside one, read from the person's folder
	// (enclosing.go).
	if err := saveEnclosing(source, s.upDir("")); err != nil {
		retire(s)
		return nil, err
	}
	if err := leaveOutNestedGit(ctxOf(r), source, s.Root, nil, s.nestedGitDir); err != nil {
		retire(s)
		return nil, err
	}
	// At the top, a repo of the copy's own in place of the person's
	// (standalone.go).
	if err := standaloneGit(ctxOf(r), source, s.Root, s.gitScratch()); err != nil {
		retire(s)
		return nil, err
	}
	// The copy's private git repo is the one mechanism for its checkpoints: its
	// first commit (Base) is the copy as opened. space.json is written only
	// after the repo and its Base are made, so a copy with a record always has
	// a working shadow, and a crash before then is remade from scratch.
	s.Nested, s.NoGitBelow = true, true
	if err := s.initShadow(ctxOf(r)); err != nil {
		copyBackend{}.Close(s)
		return nil, err
	}
	s.Shadow = true
	if err := s.record(); err != nil {
		copyBackend{}.Close(s)
		return nil, err
	}
	return s, nil
}

func (b copyBackend) Checkpoint(s *Space, name string) (Checkpoint, error) {
	if s.hasShadow() {
		return s.gitCheckpoint(context.Background(), name)
	}
	return checkpoint(s, name, b)
}

// openPlaces makes the copy of a workspace with several folders: each folder
// cloned under the copy's top in a folder of its name, as one folder's copy is
// made.
func openPlaces(r Request) (*Space, error) {
	if err := checkOpen(r); err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for i, p := range r.Places {
		if err := checkFolder(Request{ID: r.ID, Workdir: r.Workdir, Folder: p.Folder}); err != nil {
			return nil, err
		}
		if p.Name == "" || p.Name == "." || p.Name == ".." || strings.ContainsAny(p.Name, "/\\\x00") ||
			workspace.IsDotGit(p.Name) || names[strings.ToLower(p.Name)] {
			return nil, &Refusal{"each folder of the workspace needs its own name"}
		}
		names[strings.ToLower(p.Name)] = true
		for _, q := range r.Places[:i] {
			if inside(p.Folder, q.Folder) || inside(q.Folder, p.Folder) {
				return nil, &Refusal{refusedNested}
			}
		}
	}
	if s, err := Load(r.Workdir, filepath.Join(r.Workdir, r.ID)); err == nil {
		return s, nil // a retry of the job that made it
	} else if errors.Is(err, ErrOldGit) || errors.Is(err, ErrDiscardRecovery) {
		return nil, err // a copy of its own, never moved aside for a new one
	}
	s := &Space{ID: r.ID, Key: r.Key.String(), Backend: Copy, Root: filepath.Join(r.Workdir, r.ID), Workdir: r.Workdir, stop: ctxOf(r)}
	s.Dir = s.Root
	// What a failed attempt or a failed close left, with no record, is this
	// job's own: it is moved aside, never used (remove.go).
	if err := retire(s); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(s.Root, 0o700); err != nil {
		return nil, err
	}
	s.start = time.Now()
	s.BaseTaken = s.start.UnixNano()
	for _, p := range r.Places {
		dst := filepath.Join(s.Root, p.Name)
		// The folder's real path, never a link into the person's folder.
		src, err := filepath.EvalSymlinks(filepath.Clean(p.Folder))
		if err != nil {
			retire(s)
			return nil, &Refusal{"a folder of the workspace is not an existing directory"}
		}
		method, opaque, err := cloneTree(ctxOf(r), src, dst)
		if err != nil {
			retire(s)
			return nil, err
		}
		for _, o := range opaque {
			s.Opaque = append(s.Opaque, p.Name+"/"+o)
		}
		// The slowest way any folder was copied names the copy's method.
		if s.Method == "" || method == MethodCopy || (method == MethodReflink && s.Method == MethodClone) {
			s.Method = method
		}
		if err := saveFolderGit(src, s.folderGitDir(p.Name)); err != nil {
			retire(s)
			return nil, err
		}
		if err := saveEnclosing(src, s.upDir(p.Name)); err != nil {
			retire(s)
			return nil, err
		}
		name := p.Name
		if err := leaveOutNestedGit(ctxOf(r), src, dst, nil, func(rel string) string { return s.nestedGitDir(name + "/" + rel) }); err != nil {
			retire(s)
			return nil, err
		}
		if err := standaloneGit(ctxOf(r), src, dst, s.gitScratch()); err != nil {
			retire(s)
			return nil, err
		}
		s.Folders = append(s.Folders, SpaceFolder{Name: p.Name, Ref: p.Ref})
	}
	// One private git for the whole copy, its work tree the copy's top: each
	// folder's files, a repo's among them (nested.go), and what a turn puts
	// beside the folders are recorded in one history.
	s.Nested, s.NoGitBelow = true, true
	if err := s.initShadow(ctxOf(r)); err != nil {
		copyBackend{}.Close(s)
		return nil, err
	}
	s.Shadow = true
	if err := s.record(); err != nil {
		copyBackend{}.Close(s)
		return nil, err
	}
	return s, nil
}

// refusedNested: one folder of a workspace is inside another.
const refusedNested = "one folder of the workspace is inside another; name the outer folder alone, or folders side by side"

// inside says whether folder a is b or inside b, by the folders' identity on
// disk (os.SameFile), so a link, a case variant on a disk that ignores case,
// or a Unicode variant of one name is the same folder.
func inside(a, b string) bool {
	bi, err := os.Stat(b)
	if err != nil {
		return false
	}
	d, err := filepath.EvalSymlinks(a)
	if err != nil {
		return false
	}
	for {
		if di, err := os.Stat(d); err == nil && os.SameFile(di, bi) {
			return true
		}
		p := filepath.Dir(d)
		if p == d {
			return false
		}
		d = p
	}
}

// checkFolder checks what a copy of r.Folder needs.
func checkFolder(r Request) error {
	if err := checkOpen(r); err != nil {
		return err
	}
	if r.Folder == "" || !filepath.IsAbs(r.Folder) {
		return &Refusal{"the folder must be an absolute path"}
	}
	if info, err := os.Stat(r.Folder); err != nil || !info.IsDir() {
		return &Refusal{"the folder is not an existing directory"}
	}
	if holds(r.Folder, r.Workdir) {
		return &Refusal{refusedHoldsWorkdir}
	}
	return nil
}

func (copyBackend) Checkpoints(s *Space) ([]Checkpoint, error) {
	if s.hasShadow() {
		// The lock, as the other shadow reads take it, so a list never races a
		// checkpoint or a restore moving the refs.
		unlock := lock(s)
		defer unlock()
		return s.shadowCheckpoints(context.Background())
	}
	return checkpoints(s)
}

func (copyBackend) Diff(s *Space, from, to string) (workspace.Changes, error) {
	if s.hasShadow() {
		return s.gitDiff(context.Background(), from, to)
	}
	return diff(s, from, to)
}

// RestoreTo resets the copy's working files to checkpoint name through the
// copy's private git repo (reset --hard, then clean, then the restrictive modes
// git cannot store). Only the copy under s.Dir is touched, never the person's
// real folder. Both working files and checkpoint metadata are prepared beside
// the original and published together with restart recovery (discard.go).
// A copy without a shadow repo (a snapshot copy, or one made before this)
// cannot be reset, and its Discard is refused.
func (copyBackend) RestoreTo(s *Space, name string) error {
	if s.hasShadow() {
		return s.discardShadow(context.Background(), name)
	}
	return ErrNoRestore
}

// RollbackUpdate keeps the existing in-place rollback for a merge whose
// changesets could not be published. Staged Discard is a separate operation.
func (copyBackend) RollbackUpdate(s *Space, name string) error {
	if s.hasShadow() {
		return s.restoreShadow(context.Background(), name)
	}
	return ErrNoRestore
}

// UpdateFrom brings the person's folder into the copy by a three-way merge in
// the copy's private git repo (gitupdate.go). Only a shadow copy can do it; a
// snapshot-built or legacy copy has no private git and is refused.
func (copyBackend) UpdateFrom(s *Space, base string, folders FolderPaths, merge bool) (UpdateResult, error) {
	if s.hasShadow() {
		return s.updateFromFolder(context.Background(), base, folders, merge)
	}
	return UpdateResult{}, ErrNoUpdate
}

// UpdateInTurn is a running turn's own update (inturn.go). Only a shadow
// copy can do it.
func (copyBackend) UpdateInTurn(s *Space, base string, folders FolderPaths) (UpdateResult, error) {
	if s.hasShadow() {
		return s.updateInTurn(context.Background(), base, folders)
	}
	return UpdateResult{}, ErrNoUpdate
}

// Offers: a new copy of a folder keeps a private git (a shadow), so it can
// be updated and discarded, and it is made file by file. A copy built from a
// snapshot keeps none, and answers ErrNoUpdate and ErrNoRestore.
func (copyBackend) Offers() Offered { return Offered{Update: true, Discard: true, FileByFile: true} }

// Close takes the space's record away before any file of the copy goes
// (retire). A close that cannot move the copy out of its place puts the
// record back, so the copy stays whole and loads; once the copy is moved, no
// part of it is ever loaded again.
func (copyBackend) Close(s *Space) error {
	if s.Root != filepath.Join(s.Workdir, s.ID) {
		return ErrOutside
	}
	if err := retire(s); err != nil {
		return err
	}
	// Remove any legacy shared copy this close leaves unreferenced. No new copy
	// makes one; this cleans up an install that used the retired setting.
	gcLegacyShared(s.Workdir)
	return nil
}

// take walks the copy. Its Base records each file by size, modification
// time and mode, and hashes only links and files written just before the
// copy was made (baseHasher): the clone kept every file's time and mode, so
// a file unchanged in the person's folder still has them there. A later
// checkpoint walks it again against prev's files, and writes the trees of
// the folders whose files changed.
func (copyBackend) take(s *Space, t *trees, prev *treeState, save workspace.Hasher) (treeState, int, error) {
	if prev == nil && s.base != nil {
		return t.fromSnapshot(nil, nil, s.base)
	}
	if prev == nil {
		start := s.start
		if start.IsZero() {
			start = time.Now()
		}
		snap, err := s.walk(nil, baseHasher(s.stopCtx(), start, s.objectDir()))
		if err != nil {
			return treeState{}, 0, err
		}
		return t.fromSnapshot(nil, nil, snap)
	}
	return walkAgainst(s, t, prev, save)
}

// walk walks the copy, leaving out its Opaque folders. Against no prev it
// takes the Base: a folder it cannot list joins Opaque, as what the Base
// could not see is never touched. Against a prev, a folder it cannot list
// that is not opaque was seen before, so the walk fails with errNotRead
// rather than take its files as removed.
func (s *Space) walk(prev *workspace.Snapshot, hash workspace.Hasher) (*workspace.Snapshot, error) {
	snap, err := workspace.WalkLeave(s.Dir, prev, hash, workspace.LeaveOf(s.Opaque))
	if nl := (*workspace.NotListed)(nil); errors.As(err, &nl) {
		if prev != nil {
			return nil, errNotRead
		}
		s.Opaque = topmost(append(s.Opaque, nl.Folders...))
		return snap, nil
	}
	return snap, err
}

// walkAgainst walks the space's folder with prev's files, so only a file
// whose size, time or mode changed is passed to save, and records it as a
// tree edited from prev's.
func walkAgainst(s *Space, t *trees, prev *treeState, save workspace.Hasher) (treeState, int, error) {
	old, err := t.flatten(prev.Root)
	if err != nil {
		return treeState{}, 0, err
	}
	old.SetTaken(time.Unix(0, prev.Taken))
	snap, err := s.walk(old, save)
	if err != nil {
		return treeState{}, 0, err
	}
	// The walk leaves out a file it cannot read, and fails over a folder it
	// cannot list that is not opaque; checkpoint fails over either rather
	// than take it as removed.
	return t.fromSnapshot(prev, old, snap)
}

// stillThere says whether rel, a file a walk of root did not list, may
// still be there: a regular file or a link at that path, reached through
// real folders, or a folder above it that cannot be searched. A path with
// nothing at it, or with a folder, or under what is no longer a folder, is
// gone. root is looked at through an os.Root, a folder at a time.
func stillThere(root, rel string) bool {
	rt, err := os.OpenRoot(root)
	if err != nil {
		return true
	}
	defer rt.Close()
	dir := rt
	parts := strings.Split(rel, "/")
	for i, c := range parts {
		fi, err := dir.Lstat(c)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return false
		case err != nil:
			return true
		case i < len(parts)-1:
			if !fi.IsDir() {
				return false
			}
			sub, err := openSub(dir, c, fi)
			if errors.Is(err, fs.ErrNotExist) {
				return false
			}
			if err != nil {
				return true
			}
			defer sub.Close()
			dir = sub
		default:
			return fi.Mode().IsRegular() || fi.Mode()&fs.ModeSymlink != 0
		}
	}
	return false
}

// learn reads the Base content of rel from the person's folder, through the
// Lender, where the file still has the size, modification time and mode the
// Base saw. A copy built from a snapshot hashed every file, so it never
// needs to.
func (copyBackend) learn(s *Space, rel string, f workspace.File) (string, bool, bool) {
	return lend(s, rel, f, f.Size <= MaxFileDiff)
}

// openSnapshot makes a copy from r's snapshot: every file written from its
// blobs, and the Base its files as written, each with the hash its blob
// has. The Base's snapshot id must be the snapshot's.
func openSnapshot(r Request) (*Space, error) {
	if err := checkOpen(r); err != nil {
		return nil, err
	}
	if s, err := Load(r.Workdir, filepath.Join(r.Workdir, r.ID)); err == nil {
		return s, nil // a retry of the job that made it
	} else if errors.Is(err, ErrOldGit) || errors.Is(err, ErrDiscardRecovery) {
		return nil, err // a copy of its own, never moved aside for a new one
	}
	s := &Space{ID: r.ID, Key: r.Key.String(), Backend: Copy, Ref: r.Ref, Root: filepath.Join(r.Workdir, r.ID), Workdir: r.Workdir,
		Method: MethodSnapshot, Snapshot: r.Snapshot.ID, Opaque: topmost(append([]string(nil), r.Snapshot.Opaque...)),
		NoGitBelow: true, stop: ctxOf(r)}
	s.Dir = s.Root
	if err := retire(s); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(r.Workdir, 0o700); err != nil {
		return nil, err
	}
	files, err := materialise(ctxOf(r), r.Snapshot, s.Root, 0o755)
	if err != nil {
		retire(s)
		return nil, err
	}
	// The snapshot's .git is the person's: the copy's own repo is built
	// from it (standalone.go).
	if err := standaloneGit(ctxOf(r), s.Root, s.Root, s.gitScratch()); err != nil {
		retire(s)
		return nil, err
	}
	// The record last, once the Base is written (remove.go).
	if err := writeBase(s, files); err != nil {
		retire(s)
		return nil, err
	}
	if err := s.record(); err != nil {
		retire(s)
		return nil, err
	}
	// A copy built from a snapshot keeps its checkpoints the Merkle way and has
	// no shadow repo: its runner is remote, where a discard is not offered yet,
	// so RestoreTo refuses and nothing resets it.
	return s, nil
}

// writeBase records files, every one hashed, as s's Base, and checks its
// snapshot id is the one s was built from.
func writeBase(s *Space, files *workspace.Snapshot) error {
	s.base = files
	defer func() { s.base = nil }()
	c, err := checkpoint(s, Base, copyBackend{})
	if err != nil {
		return err
	}
	if c.Root != s.Snapshot {
		return ErrSnapshot
	}
	return nil
}

// copyTree copies the folder src to dst, which must not exist: folders,
// files and symbolic links, with their modes and modification times. A file
// it cannot read, a socket or a device, is left out, as a Snapshot leaves it
// out. Each file is a reflink where the disk has them. It stops with ctx's
// error when ctx ends, within one entry or one chunk of a file, and leaves
// what it copied for its caller to remove (#95).
//
// src is read only through an os.Root opened on it, each folder as a root of
// its own (workspace.OpenIn): src may be a copy a turn writes while it is
// read, and a folder it swaps for a link is never followed out of it.
func copyTree(ctx context.Context, src, dst string) (string, []string, error) {
	// src itself is never followed, and a link there is no folder to copy:
	// an os.Root opened on it would open its target (a git store's objects
	// folder moved to another disk would be copied whole and pass as a store
	// of its own; a person's folder named through a link would be read
	// through it). Callers resolve the folder they mean first.
	at, err := os.Lstat(src)
	if err != nil {
		return "", nil, err
	}
	if !at.IsDir() {
		return "", nil, errNotRead
	}
	rt, err := os.OpenRoot(src)
	if err != nil {
		return "", nil, err
	}
	defer rt.Close()
	top, err := rt.Stat(".")
	if err != nil {
		return "", nil, err
	}
	// The folder the root opened is the one looked at, not a link put there
	// since.
	if !os.SameFile(at, top) {
		return "", nil, errNotRead
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	files, linked := 0, 0
	var opaque []string
	// A folder it cannot list, or one holding an entry it cannot look at, is
	// left out with all it holds, and named (Space.Opaque).
	// Under a strict context (strictCopy) anything left out, a folder or a
	// file, fails the copy instead.
	strict, missed := ctx.Value(strictCopy{}) != nil, false
	leave := func(rel string) {
		missed = true
		opaque = append(opaque, rel)
	}
	// Each folder made, by its path under dst, with the mode and time it is
	// given once filled.
	type made struct {
		rel  string
		info fs.FileInfo
	}
	var dirs []made
	if err := os.Mkdir(dst, top.Mode().Perm()|0o700); err != nil {
		return "", nil, err
	}
	// dst is written only through a root on it too: what is made there is
	// looked up in it only, so nothing set on a folder or a file it holds
	// reaches outside it, whatever it holds.
	dt, err := os.OpenRoot(dst)
	if err != nil {
		return "", nil, err
	}
	defer dt.Close()
	dirs = append(dirs, made{".", top})
	var walk func(dir *os.Root, rel string, to *os.Root) error
	walk = func(dir *os.Root, rel string, to *os.Root) error {
		list, err := folderNames(dir)
		switch {
		case err != nil && rel == "":
			return err
		case errors.Is(err, fs.ErrNotExist):
			return nil // gone during the walk
		case err != nil:
			leave(rel) // its listing failed
			return nil
		}
		for _, name := range list {
			if cerr := ctx.Err(); cerr != nil {
				return cerr
			}
			r := path.Join(rel, name)
			info, err := dir.Lstat(name)
			if errors.Is(err, fs.ErrNotExist) {
				continue // gone during the walk
			}
			if err != nil {
				if rel == "" {
					return err // the root cannot be searched
				}
				leave(rel) // its folder cannot be searched
				return nil
			}
			switch {
			case info.IsDir():
				// Writable by its owner while it is filled; the mode is set after.
				if err := to.Mkdir(name, info.Mode().Perm()|0o700); err != nil {
					return err
				}
				sub, err := openSub(dir, name, info)
				if errors.Is(err, fs.ErrNotExist) {
					continue // gone, or no longer that folder
				}
				if err != nil {
					leave(r)
					continue
				}
				toSub, err := to.OpenRoot(name)
				if err != nil {
					sub.Close()
					return err
				}
				dirs = append(dirs, made{r, info})
				err = walk(sub, r, toSub)
				sub.Close()
				toSub.Close()
				if err != nil {
					return err
				}
			case info.Mode()&fs.ModeSymlink != 0:
				target, err := dir.Readlink(name)
				if err != nil {
					missed = true
					continue
				}
				if err := to.Symlink(target, name); err != nil {
					return err
				}
			case info.Mode().IsRegular():
				beforeRead(r)
				in, err := workspace.OpenIn(dir, name, info)
				if err != nil {
					missed = true
					continue
				}
				out, err := to.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
				if err != nil {
					in.Close()
					return err
				}
				ok, err := copyInto(ctx, in, out, info.Mode().Perm(), true)
				in.Close()
				if err != nil {
					return err
				}
				files++
				if ok {
					linked++
				}
				_ = to.Chtimes(name, info.ModTime(), info.ModTime())
				if files == 1 && ctx.Value(holdCopy{}) != nil {
					<-ctx.Done()
					return ctx.Err()
				}
			}
		}
		return nil
	}
	if err := walk(rt, "", dt); err != nil {
		return "", nil, err
	}
	// A folder left out may have been made, and partly filled, before it
	// failed: it is not in the copy at all, as it is not in a snapshot.
	opaque = topmost(opaque)
	for _, rel := range opaque {
		if err := removeMade(dt, rel); err != nil {
			return "", nil, err
		}
	}
	// Folder modes, deepest first, now that nothing more is written in them:
	// only the folders this copy made, each looked up in dst.
	beforeModes()
	for i := len(dirs) - 1; i >= 0; i-- {
		d := dirs[i]
		r := filepath.FromSlash(d.rel)
		_ = dt.Chmod(r, d.info.Mode().Perm()|0o700)
		_ = dt.Chtimes(r, d.info.ModTime(), d.info.ModTime())
	}
	if strict && missed {
		return "", nil, errNotRead
	}
	if files > 0 && linked == files {
		return MethodReflink, opaque, nil
	}
	return MethodCopy, opaque, nil
}

// folderNames are the names the folder dir holds, sorted.
func folderNames(dir *os.Root) ([]string, error) {
	d, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	list, err := d.Readdirnames(-1)
	sort.Strings(list)
	return list, err
}

// openSub opens the folder name of dir as a root of its own, when it is
// still the folder info (its Lstat) describes; one gone, or no longer that
// folder, is fs.ErrNotExist.
func openSub(dir *os.Root, name string, info fs.FileInfo) (*os.Root, error) {
	sub, err := dir.OpenRoot(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return nil, fs.ErrNotExist
		}
		return nil, err
	}
	fi, err := sub.Stat(".")
	if err != nil {
		sub.Close()
		return nil, err
	}
	if !fi.IsDir() || !os.SameFile(fi, info) {
		sub.Close()
		return nil, fs.ErrNotExist
	}
	return sub, nil
}

// topmost is folders, sorted, without any that is one of the others or
// inside one. Sorting alone does not put a folder next to what it holds
// ("a-b" sorts between "a" and "a/b"), so each is checked against all kept.
func topmost(folders []string) []string {
	sort.Strings(folders)
	var out []string
	for _, f := range folders {
		if !underAny(f, out) {
			out = append(out, f)
		}
	}
	return out
}

// beforeModes is called by copyTree between its two passes: a test swaps
// a folder there.
var beforeModes = func() {}

// removeMade removes what copyTree made at rel under dt, made writable
// first, looked up in dt only.
func removeMade(dt *os.Root, rel string) error {
	r := filepath.FromSlash(rel)
	_ = dt.Chmod(r, 0o700)
	if sub, err := dt.OpenRoot(r); err == nil {
		openUp(sub, "")
		sub.Close()
	}
	return dt.RemoveAll(r)
}

var errUnreadable = errors.New("isolation: unreadable")

// copyChunk is how much of a file copyFile copies between two looks at its
// context: a stop waits for one chunk at most. io.CopyN keeps the kernel's
// own copy (copy_file_range, sendfile) for each chunk.
const copyChunk = 32 << 20

// copyFile copies the file src to dst, which must not exist, with mode
// perm: a reflink when tryReflink and the disk has them, else byte by byte,
// until ctx ends. It answers whether it was a reflink. A src it cannot open
// is errUnreadable.
func copyFile(ctx context.Context, src, dst string, perm fs.FileMode, tryReflink bool) (bool, error) {
	in, err := os.Open(src)
	if err != nil {
		return false, errUnreadable
	}
	defer in.Close()
	return copyFrom(ctx, in, dst, perm, tryReflink)
}

// copyFrom is copyFile of the open file in.
func copyFrom(ctx context.Context, in *os.File, dst string, perm fs.FileMode, tryReflink bool) (bool, error) {
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return false, err
	}
	return copyInto(ctx, in, out, perm, tryReflink)
}

// copyAt copies the file src, the runner's own, to the new entry name of d.
func copyAt(src string, d *os.Root, name string, perm fs.FileMode, tryReflink bool) error {
	in, err := os.Open(src)
	if err != nil {
		return errUnreadable
	}
	defer in.Close()
	out, err := d.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	_, err = copyInto(context.Background(), in, out, perm, tryReflink)
	return err
}

// copyInto copies the open file in to the new file out, which it closes,
// and gives out the mode perm by its descriptor.
func copyInto(ctx context.Context, in, out *os.File, perm fs.FileMode, tryReflink bool) (bool, error) {
	if tryReflink && reflink(out, in) {
		err := out.Chmod(perm)
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		return err == nil, err
	}
	var err error
	for err == nil {
		if err = ctx.Err(); err != nil {
			break
		}
		var n int64
		n, err = io.CopyN(out, in, copyChunk)
		if err == io.EOF || (err == nil && n < copyChunk) {
			err = nil
			break
		}
	}
	if err == nil {
		err = out.Chmod(perm) // the umask narrowed it
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return false, err
}

// Clone makes dst, which must not exist, a copy of the file src: a
// copy-on-write clone where the disk has one, a plain copy otherwise.
func Clone(src, dst string) error { return cloneFile(src, dst, 0o600) }

// strictCopy marks a context whose copyTree fails on anything it would leave
// out (a folder it cannot list, a file or a link it cannot read), where what
// is copied stands in for an original that goes next (a discard, discard.go).
type strictCopy struct{}
