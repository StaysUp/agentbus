// Package isolation is the runner's side of a session's files: it gives a
// session its own copy, so its turns change nothing of the person's until a
// change is applied, and records the copy as it was at each moment.
//
// It never writes the person's folder. Reading it and writing it is the
// folder side's (package connector): a snapshot of the folder going out, a
// turn's changes coming back. A runner builds its copy from a snapshot
// (Request.Snapshot, the files from a blob store), or, on the local fast
// path, where the connector is in this process and shares the disk, by a
// clone or an overlay of the folder itself (Request.Folder) as before; and
// it reads the base content of a file its turn changed from its own saved
// files, the snapshot's blobs, or, on the local fast path only, through the
// connector (Lender).
//
// A Backend makes the copy (Open), records it as it is at a moment
// (Checkpoint) and says what changed between two checkpoints (Diff), and
// removes the copy and its checkpoints (Close). One backend owns the whole
// lifecycle of a Space, so nothing above this package makes, finds or
// removes copies by itself. What a checkpoint holds that differs from the
// base goes out as a workspace.Changeset (ChangesetOf), with the saved files
// it names (Blob): an apply needs nothing else.
//
// Two backends make copies. copy copies the folder: a copy-on-write clone
// where the disk has one (APFS on macOS, a reflink on Linux), a plain copy
// otherwise, or the files of a snapshot. overlay (Linux) mounts an overlayfs
// over the session's own read-only copy of the folder or snapshot
// (overlay_linux.go). AgentBus picks between them itself (Pick); the person
// does not choose. A third, the git worktree, retired in 0.6.12: a worktree an
// older version made can still be applied and closed, never used for a turn
// (git.go). A local copy keeps its checkpoints as commits in a private git
// repo of its own, invisible to the person, which also computes its diffs and
// resets it on a discard (gitshadow.go); an overlay and a snapshot-built copy
// keep checkpoints the Merkle way: a tree of every file's
// size, modification time, mode and hash, and a copy of each file a checkpoint
// saw change. Hashes are taken only where a file's size or time says it changed
// (checkpoint), and a copy made by clone records its base by size, time and
// mode only, as the clone keeps each file's time: hashing every file of a
// 50,000-file folder costs about 2 s on an APFS Mac (measured 2026-11-10).
// A checkpoint whose files are all hashed has a snapshot id (Checkpoint.Root):
// the same on any machine for the same files. Pick is the fastest backend
// this machine has. A VM backend is one more implementation of Backend.
//
// On disk, under the runner's workdir: the copy at <workdir>/<id>, and the
// space's own record at <workdir>/.isolation/<id>: space.json, the
// checkpoints, the saved files, and an overlay's lower layer. A space
// shares nothing with another, so closing it removes everything it made.
package isolation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/staysup/agentbus/workspace"
)

// Backend names, as a space records them.
const (
	Copy    = "copy"
	Overlay = "overlay"
)

// Base is the name of a space's first checkpoint, taken when it is opened:
// the person's folder as it was then.
const Base = "base"

// Backend makes and keeps isolated copies of a folder.
type Backend interface {
	Name() string
	// Open makes the copy r asks for and takes its Base checkpoint. Opening
	// the same r.ID again, as a retried job does, returns the space already
	// there. A Refusal says, in words for the person, why it cannot be made.
	Open(r Request) (*Space, error)
	// Checkpoint records the space's files under name. When nothing changed
	// since the latest checkpoint it returns that one and records nothing,
	// so a checkpoint at each turn's start and end costs a walk of the
	// folder when the turn changed nothing. A name already taken returns
	// that checkpoint.
	Checkpoint(s *Space, name string) (Checkpoint, error)
	// Checkpoints are the space's checkpoints, oldest first.
	Checkpoints(s *Space) ([]Checkpoint, error)
	// Diff is what changed from one checkpoint to a later one.
	Diff(s *Space, from, to string) (workspace.Changes, error)
	// RestoreTo resets the space's working files to checkpoint name (Base for
	// the copy as it was first made): a file changed since name goes back to
	// it, a file added since is removed, a file removed since returns. It is
	// the copy side of Discard. A backend that cannot do it yet returns
	// ErrNoRestore, and the person's real folder is never touched.
	RestoreTo(s *Space, name string) error
	// RollbackUpdate undoes an update whose merged changesets could not be
	// published. Unlike Discard it must restore the pre-update head, not
	// preserve an unrecorded merge as a failed Discard preserves edits.
	RollbackUpdate(s *Space, name string) error
	// UpdateFrom brings the person's folders as they are now (folders finds
	// each by its reference) into the copy by a three-way merge: base is the checkpoint the folder last
	// matched (the last applied one, or Base), the copy's head is "ours", and a
	// fresh snapshot of the folder is "theirs". A clean merge records the folder
	// state and the merge as two new checkpoints (UpdateResult.Theirs and
	// .Merged) and leaves the copy holding the merge; a real conflict changes
	// nothing and names the files (UpdateResult.Conflicts). The person's folder
	// is only read, never written. With merge, a conflict does not leave the
	// copy unchanged: the conflicting files go into the merge holding both sides
	// between git's conflict markers, the merge is recorded as on a clean merge
	// (so the folder baseline moves to theirs), and UpdateResult.Unresolved
	// names them for the agent to resolve. A conflict markers cannot show
	// (UpdateResult.Unmergeable) makes the merge change nothing, as an update
	// does, so no side wins silently. A backend that cannot do it returns
	// ErrNoUpdate.
	UpdateFrom(s *Space, base string, folders FolderPaths, merge bool) (UpdateResult, error)
	// UpdateInTurn is a running turn's own update, made while its agent waits
	// on a model call (inturn.go): the copy as it stands is committed first
	// (UpdateResult.Ours), under an id fresh for each call, then the folders
	// are merged in as UpdateFrom with merge does, and the merge is written
	// into the copy path by path, never over a change made since the copy
	// was saved (UpdateResult.Left names those files). What it did is kept
	// in the copy's private git (UpdatesBetween). base is the checkpoint the
	// folder last matched ("" for Base). A backend that cannot do it returns
	// ErrNoUpdate.
	UpdateInTurn(s *Space, base string, folders FolderPaths) (UpdateResult, error)
	// Close removes the copy and everything the space kept.
	Close(s *Space) error
	// Offers is what a new copy of a folder made by this backend offers
	// besides checkpoints and diffs, for a caller that must know before it
	// asks (a test that waits on one, say).
	Offers() Offered
}

// Offered is what a backend's new copy of a folder offers (Backend.Offers).
type Offered struct {
	// Update: UpdateFrom and UpdateInTurn bring the folder in. False, they
	// answer ErrNoUpdate.
	Update bool
	// Discard: RestoreTo resets the copy. False, it answers ErrNoRestore.
	Discard bool
	// FileByFile: the copy is made file by file, so a copy under way can be
	// stopped, and held for a test (Request.HoldCopy), and its files are
	// seen at its path from outside the runner's mount namespace.
	FileByFile bool
}

// OffersOf is what a new copy made by method (a Plan's Method, as a runner
// reports each folder's) offers, asked of the backend that makes it; false
// for a method no backend makes.
func OffersOf(method string) (Offered, bool) {
	switch method {
	case MethodOverlay:
		return registry[Overlay].Offers(), true
	case MethodClone, MethodReflink, MethodCopy:
		return registry[Copy].Offers(), true
	}
	return Offered{}, false
}

// UpdateResult is what an UpdateFrom did. On a clean merge Clean is true,
// Theirs names the checkpoint recorded for the folder's current state (the new
// baseline the folder matches) and Merged names the checkpoint the copy now
// holds (the merge of the session's work and the folder). On a real conflict
// Clean is false, Conflicts names the folder-relative files that conflicted
// (sorted), and nothing changed.
type UpdateResult struct {
	Clean     bool
	Theirs    string
	Merged    string
	Conflicts []string
	// Unresolved, on a merge (UpdateFrom with merge) that met a conflict: the
	// files the merge left holding conflict markers, sorted. Clean is true and
	// Theirs and Merged are set, as on a clean merge.
	Unresolved []string
	// Unmergeable, on a merge that changed nothing: the conflicting files
	// conflict markers cannot show (binary, a link, removed on one side),
	// sorted. Clean is false and Conflicts names every conflict.
	Unmergeable []string
	// PriorHead is the copy's head checkpoint before the merge (ours). On a
	// clean merge the copy is advanced to Merged; a caller whose own later step
	// fails (publishing the changesets, say) resets the copy to PriorHead to undo
	// the merge, so the copy matches control's unchanged view.
	PriorHead string
	// Ours, on UpdateInTurn: the checkpoint of the copy as it stood before
	// the merge, the merge's first parent.
	Ours string
	// Left, on UpdateInTurn: the files changed after the copy was saved,
	// which the write did not write over, sorted. They are in Unresolved too.
	Left []string
	// Kept, on UpdateInTurn: what paths held when the write replaced them,
	// where it was not what the update had saved. Each is in the copy's
	// private git, never a file of the copy (KeptContent reads one).
	Kept []Kept
	// Finished, on UpdateInTurn: the records of earlier updates this call
	// finished before it made its own, oldest first. Set with an error too.
	Finished []Update
}

// FolderPaths finds the person's folder of a reference on this machine: the
// runner's folder registry. ok is false for a folder it does not hold.
type FolderPaths func(ref string) (path string, ok bool)

// ErrNoFolder: an update found no folder on this machine for a part of the copy.
var ErrNoFolder = errors.New("isolation: a folder of the copy is not on this machine")

// ErrNoRestore: this backend cannot reset a copy to a checkpoint yet, so a
// Discard of a workspace on it is refused with a plain message for the person.
var ErrNoRestore = errors.New("Discard is not available for this workspace yet")

// ErrPartialRestore marks a reset error after the work tree may have changed.
var ErrPartialRestore = errors.New("isolation: reset may have changed the copy")

// ErrNoUpdate: this backend cannot update a copy from the folder (it keeps no
// private git repo -- a snapshot-built or overlay copy, or one from before the
// shadow landed), so an update of a workspace on it is refused with a plain
// message for the person.
var ErrNoUpdate = errors.New("Update from your folder is not available for this workspace")

// Request is the copy a session asks for.
type Request struct {
	ID      string // the space's name under Workdir: the job that opens it
	Workdir string // the runner's folder for copies
	// Key is the copy's key (workspace.KeyOf of the job's workspace and
	// session), kept in its record: every part of the copy is listed by it.
	// The zero key keeps the space's id as its key, as every copy made
	// before keys were kept is keyed.
	Key workspace.CopyKey
	// Folder is the person's folder, copied as it is now: the local fast
	// path, where the folder is on this machine's disk. Snapshot, instead,
	// is a snapshot of it, built from its blobs.
	Folder   string
	Snapshot *Snapshot
	// Ref is the folder's reference, kept with the space: the Lender reads
	// the folder by it.
	Ref string
	// Places, in place of Folder and Ref, for a workspace with several folders
	// (copy backend only): each folder, copied under the copy's top in a
	// folder of its name.
	Places []Place
	// From, in place of Folder, Snapshot, Repo and Places: the copy is made
	// from another space on this runner, as it was at its checkpoint
	// FromCheckpoint (fork.go). Copy backend only.
	From           *Space
	FromCheckpoint string
	// Ctx, when not nil, stops the copy while it is made: a folder copied
	// file by file, a snapshot's blobs fetched, the first checkpoint. Open
	// then answers Ctx's error, and what it made has no record (remove.go).
	Ctx context.Context
	// HoldCopy, for tests only (AGENTBUS_TEST_HOLD_COPY): a folder copied file
	// by file stops after its first file and waits there until Ctx ends, so a
	// test always stops a copy that is not whole. Without Ctx it does nothing.
	HoldCopy bool
}

// Space is one session's isolated copy.
type Space struct {
	ID      string `json:"id"`
	Backend string `json:"backend"`
	// Ref is the person's folder the copy was made from, by its reference
	// (package folders). Empty for a worktree an older version made from a
	// repo and a base.
	// The path is never kept: a space made before references kept it as
	// source, which Load turns into Ref.
	Ref    string `json:"ref,omitempty"`
	Source string `json:"source,omitempty"`
	// Snapshot: the snapshot id the copy was built from, when it was.
	Snapshot string `json:"snapshot,omitempty"`
	// Root is the copy at <workdir>/<id>. Dir is where turns run: Root, or,
	// in a worktree an older version made, the same subfolder inside it as
	// Source was inside its repo.
	Root string `json:"root"`
	Dir  string `json:"dir"`
	// Repo and Base, for a worktree an older version made (RetiredGit): the
	// repo and the commit the worktree began at.
	Repo string `json:"repo,omitempty"`
	Base string `json:"base,omitempty"`
	// Method, for copy: clone (copy-on-write), reflink, or copy (a plain
	// copy); overlay for overlay.
	Method string `json:"method,omitempty"`
	// Shadow, for a local copy: the copy carries a private git repo that
	// records its checkpoints, computes its diffs and resets it on a discard
	// (gitshadow.go). It is set once the repo and its Base commit are made,
	// and space.json is written only then, so a copy with a record always has
	// a working shadow. A copy built from a snapshot, or one made before this,
	// has none: it keeps checkpoints the Merkle way and cannot be reset.
	Shadow bool `json:"shadow,omitempty"`
	// Nested, for a shadow copy made since 0.6.6: its private git records the
	// files of every committed repo inside it, as its own (nested.go). A copy
	// made before records such a repo by its commit only, as it always has.
	Nested bool `json:"nested,omitempty"`
	// NoGitBelow: the copy holds no .git below its top (nestedgit.go), as
	// every copy made since 0.6.11 does. A copy made before is refused when
	// it is loaded (Load, ErrOldGit).
	NoGitBelow bool `json:"no_git_below,omitempty"`
	// Folders, for a copy of several folders: each folder, in order, by the
	// name of the folder under the copy's top that holds it, and its
	// reference. Empty for a copy of one folder, which is the copy's top.
	Folders []SpaceFolder `json:"folders,omitempty"`
	// BaseTaken, for a copy made from the person's folder itself (a clone, a
	// copy or an overlay's lower layer): when it began reading the folder, in
	// Unix nanoseconds. Its Base records files by size, time and mode only,
	// so the folder side trusts those only for a file whose change time is
	// older than this (workspace.Keeps). 0 for a copy made before 0.6.7, or
	// one whose Base hashed every file.
	BaseTaken int64 `json:"base_taken,omitempty"`
	// Opaque are the folders, by slash path from the copy's top, its Base
	// could not list: in the person's folder (left out of the copy) or in
	// the copy. What the Base could not see is never touched: every later
	// checkpoint leaves each one out with all it holds, whatever a turn
	// puts there, so no apply writes or removes anything in it. Any other
	// folder a checkpoint cannot list fails it (errNotRead). Fixed when the
	// copy is made.
	Opaque []string `json:"opaque,omitempty"`
	// From and FromCheckpoint, for a copy made from another copy (fork.go):
	// the source space's id and the checkpoint the copy's Base holds.
	From           string `json:"from,omitempty"`
	FromCheckpoint string `json:"from_checkpoint,omitempty"`
	// Fallback: why the backend asked for could not be used, and which one
	// was, as For's choice fell back. Empty when it was used.
	Fallback string `json:"fallback,omitempty"`

	Workdir string `json:"-"`
	// Blobs, when not nil, reads blobs the space's saved files lack: the
	// snapshot's, for a copy built from one. Lender, when not nil, reads
	// the person's folder on the local fast path. The runner sets both.
	Blobs  BlobSource `json:"-"`
	Lender Lender     `json:"-"`
	// Key is the copy's key (workspace.CopyKey), as its record keeps it;
	// Load fills it with the space's id for a record that keeps none, a copy
	// made before keys were kept. Read it as CopyKey.
	Key string `json:"key,omitempty"`
	// TempRoots, for a close: the folders outside the workdir where the
	// copy's turns keep their temps, under its key (<root>/<key>). A close
	// removes them with the copy: everything of a copy is its backend's to
	// remove (ClearKeyTemps). Never written to space.json.
	TempRoots []string `json:"-"`
	// start: when Open began making the copy (baseHasher).
	start time.Time
	// base, while a copy built from a snapshot takes its Base: its files.
	base *workspace.Snapshot
	// stop, while Open makes the copy: the request's context, so the Base's
	// hashes stop with it. record clears it.
	stop context.Context
}

// stopCtx is what stops work on s: Open's context while it makes the copy,
// else one that never ends.
func (s *Space) stopCtx() context.Context {
	if s.stop != nil {
		return s.stop
	}
	return context.Background()
}

// SpaceFolder is one folder of a copy of several: the folder under the copy's
// top that holds it, and the person's folder it was copied from.
type SpaceFolder struct {
	Name string `json:"name"`
	Ref  string `json:"ref"`
}

// readNow records now as when s began reading the person's folder, and
// answers it.
func (s *Space) readNow() time.Time {
	now := time.Now()
	s.BaseTaken = now.UnixNano()
	return now
}

// Place is one folder of a copy of several: the person's folder (on this
// machine), its reference, and the name of the folder under the copy's top
// that holds it.
type Place struct {
	Name   string
	Folder string
	Ref    string
}

// Checkpoint is one recorded state of a space.
type Checkpoint struct {
	Name  string    `json:"name"`
	Seq   int       `json:"seq"`
	Time  time.Time `json:"time"`
	Files int       `json:"files"`
	// Root is the checkpoint's snapshot id: the hex SHA-256 of its top
	// folder's tree (tree.go). Equal files give an equal id, on any machine.
	Root string `json:"root,omitempty"`
}

// Refusal is a space that cannot be made, in words for the person.
type Refusal struct{ Msg string }

func (r *Refusal) Error() string { return r.Msg }

// Errors of this package. Each is fixed wording: none quotes a path.
var (
	ErrNoSpace = errors.New("isolation: no isolated copy is kept for this folder")
	// ErrSpaceUnread: a copy's record is there but cannot be read or does not
	// match its id. The copy may still hold work, so it is never taken as gone.
	ErrSpaceUnread  = errors.New("isolation: the isolated copy's record cannot be read")
	ErrNoCheckpoint = errors.New("isolation: no checkpoint of that name")
	ErrBadName      = errors.New("isolation: a checkpoint name is letters, digits, _ . and -")
	ErrOrder        = errors.New("isolation: from must be an earlier checkpoint than to")
	ErrTruncated    = errors.New("isolation: the folder has more files than a checkpoint holds, so it cannot be applied")
	ErrOutside      = errors.New("isolation: the folder is not under this runner's workdir")
	// ErrOldGit: a copy made before 0.6.11 may hold a .git below its top that
	// leads to the person's repo (nestedgit.go). It is refused, never
	// repaired: its session is closed and a new one started.
	ErrOldGit = errors.New("isolation: the copy was made by a version older than 0.6.11")
)

var registry = map[string]Backend{Copy: copyBackend{}, Overlay: overlayBackend{}}

// Get is the backend of that name.
func Get(name string) (Backend, bool) {
	b, ok := registry[name]
	return b, ok
}

// Names are the backends, sorted.
func Names() []string {
	out := make([]string, 0, len(registry))
	for n := range registry {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Pick is the backend a new copy of a folder gets. AgentBus chooses it; the
// person does not (the isolation setting retired in 0.6.12):
//
//	macOS  copy: one clonefile(2) of the folder.
//	Linux  overlay where this runner can mount one, else copy (reflinks on
//	       xfs and btrfs, a plain copy otherwise).
//
// A fallback is not an error: the space's Fallback says why.
func Pick() Backend {
	if runtime.GOOS == "linux" {
		return fallback{registry[Overlay], registry[Copy]}
	}
	return registry[Copy]
}

// Unavailable: a backend cannot make copies on this machine, and why, in
// words for the person.
type Unavailable struct{ Backend, Why string }

func (u *Unavailable) Error() string { return u.Backend + " cannot be used here: " + u.Why }

// fallback opens a space with first, or with then when first is
// Unavailable. The space's own backend does everything after Open.
type fallback struct{ first, then Backend }

func (f fallback) Name() string { return f.first.Name() }

func (f fallback) Open(r Request) (*Space, error) {
	s, err := f.first.Open(r)
	var u *Unavailable
	if !errors.As(err, &u) {
		return s, err
	}
	if s, err = f.then.Open(r); err != nil {
		return nil, err
	}
	if s.Fallback == "" {
		s.Fallback = u.Error() + "; " + f.then.Name() + " was used"
		if err := s.save(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (f fallback) own(s *Space) Backend {
	if b, ok := Get(s.Backend); ok {
		return b
	}
	return f.then
}

func (f fallback) Checkpoint(s *Space, name string) (Checkpoint, error) {
	return f.own(s).Checkpoint(s, name)
}
func (f fallback) Checkpoints(s *Space) ([]Checkpoint, error) { return f.own(s).Checkpoints(s) }
func (f fallback) RestoreTo(s *Space, name string) error      { return f.own(s).RestoreTo(s, name) }
func (f fallback) RollbackUpdate(s *Space, name string) error {
	return f.own(s).RollbackUpdate(s, name)
}
func (f fallback) UpdateFrom(s *Space, base string, folders FolderPaths, merge bool) (UpdateResult, error) {
	return f.own(s).UpdateFrom(s, base, folders, merge)
}

// Offers is first's: the backend a new copy gets where it can be used.
func (f fallback) Offers() Offered { return f.first.Offers() }

func (f fallback) UpdateInTurn(s *Space, base string, folders FolderPaths) (UpdateResult, error) {
	return f.own(s).UpdateInTurn(s, base, folders)
}
func (f fallback) Diff(s *Space, from, to string) (workspace.Changes, error) {
	return f.own(s).Diff(s, from, to)
}
func (f fallback) Close(s *Space) error { return f.own(s).Close(s) }

// stateFolder holds each space's record, under the workdir. Its name starts
// with a dot, so it can never be a job id.
const stateFolder = ".isolation"

func stateDir(workdir, id string) string { return filepath.Join(workdir, stateFolder, id) }

// OverlayWorkFolder is the work folder overlayfs makes, mode 000, inside the
// workdir of the overlay mount of space id under workdir. It is overlayfs's
// own and holds no file of the copy; a scan of the runner's folder that
// cannot open it has missed nothing of a turn's.
func OverlayWorkFolder(workdir, id string) string {
	return filepath.Join(stateDir(workdir, id), "w", "work")
}

// RecordPath is where the record of the space id under workdir is, for a
// runner's own log: a person whose record cannot be read finds it there.
func RecordPath(workdir, id string) string { return filepath.Join(stateDir(workdir, id), "space.json") }

func (s *Space) state() string { return stateDir(s.Workdir, s.ID) }

// cachesFolder holds each space's own cache folder, under the workdir,
// beside the copies and never in a space's state. Its name starts with a
// dot, so it can never be a job id.
const cachesFolder = ".caches"

// CacheDir is s's own cache folder: a Copy turn's commands keep their build
// and package caches there by default (run's cacheEnv). Close removes it with
// the state. The folder is made by the turn that uses it. It is not in the
// state, which holds the checkpoints a diff and an apply are made from: a
// Copy turn writes its cache, and its wall denies everything in the data
// folder but the way to the folders it writes, so no state folder may be on
// that way (found in review 2026-11-28).
func CacheDir(s *Space) string { return filepath.Join(s.Workdir, cachesFolder, s.ID) }

// tempsFolder holds each space's own folder of session state folders, under
// the workdir beside the caches, never in a space's state (CacheDir says
// why). Its name starts with a dot, so it can never be a job id.
const tempsFolder = ".temps"

// TempDir is s's own folder of its sessions' state folders: a harness that
// keeps its state per session in a wall keeps it in <session>.state here
// (run's harness.StateDir.Session). A walled turn's TMPDIR is not here: it
// is a folder of the turn's own at a short path (run's TurnTemps). Close
// removes it with the cache. The turn that uses it makes it.
func TempDir(s *Space) string { return filepath.Join(s.Workdir, tempsFolder, s.ID) }

// filesFolder holds each workspace's uploaded session files, under the
// workdir beside caches and temps, never inside the copy so no uploaded file
// enters a diff or an apply. Its name starts with a dot, so it can never be
// a space id.
const filesFolder = ".files"

// FilesDir is a workspace's folder of uploaded session files under workdir.
// Close removes it with the workspace.
func FilesDir(workdir, workspace string) string {
	return filepath.Join(workdir, filesFolder, workspace)
}

// SessionFilesDir is one session's folder of uploaded files inside its
// workspace's FilesDir. A walled turn reads it read-only (wall.Spec.Read).
func SessionFilesDir(workdir, workspace, session string) string {
	return filepath.Join(FilesDir(workdir, workspace), session)
}

// Load finds the space whose copy holds dir, a folder at or inside a copy
// under workdir, as a session's workspace names it. A folder with no space
// record, such as a worktree made before this package kept one, is
// ErrNoSpace. A record that is there but cannot be read, or names another
// space, is ErrSpaceUnread.
//
// Every space is loaded here, so this is where the one rule for git below a
// copy's top holds for a copy made before 0.6.11 (nestedgit.go): a copy not
// marked clean (NoGitBelow) fails the load with ErrOldGit, and nothing runs
// in it.
func Load(workdir, dir string) (*Space, error) {
	id, err := spaceID(workdir, dir)
	if err != nil {
		return nil, err
	}
	// A Discard may have moved the old record aside before the runner
	// stopped. Recover it before interpreting a missing space.json.
	unlock := lock(&Space{ID: id, Workdir: workdir})
	defer unlock()
	if err := (&Space{ID: id, Workdir: workdir, Root: filepath.Join(workdir, id)}).recoverDiscard(); err != nil {
		return nil, err
	}
	s, err := loadRecord(workdir, id)
	if err != nil {
		return s, err
	}
	if s.oldGit() {
		return nil, ErrOldGit
	}
	return s, nil
}

// LoadFolder is Load of the folder path as the disk finds it: a symbolic
// link on the way, in path or in workdir, is followed first, so a folder that
// leads into a copy through a link is that copy's. A path the disk does not
// have yet (a folder inside an overlay copy not mounted since a restart) is
// found through the deepest folder above it that the disk has.
func LoadFolder(workdir, path string) (*Space, error) {
	wd, err := filepath.EvalSymlinks(workdir)
	if err != nil {
		return nil, ErrNoSpace
	}
	s, err := Load(wd, realPath(path))
	if err != nil {
		return nil, err
	}
	s.Workdir = workdir
	return s, nil
}

// realPath is p with every link on the way followed, as far as the disk has
// it: the rest of p, past the deepest folder the disk finds, is kept as
// written.
func realPath(p string) string {
	rest := ""
	for {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return filepath.Join(p, rest)
		}
		rest = filepath.Join(filepath.Base(p), rest)
		p = parent
	}
}

// loadRecord reads the record of the space id under workdir.
func loadRecord(workdir, id string) (*Space, error) {
	b, err := os.ReadFile(filepath.Join(stateDir(workdir, id), "space.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNoSpace
	}
	if err != nil {
		return nil, ErrSpaceUnread
	}
	var s Space
	if err := json.Unmarshal(b, &s); err != nil || s.ID != id {
		return nil, ErrSpaceUnread
	}
	s.Workdir = workdir
	// The key is read once, here: a record that keeps none is keyed by its
	// space's id.
	if s.Key == "" {
		s.Key = s.ID
	}
	if s.Ref == "" && s.Source != "" {
		s.Ref = folderRef(s.Source)
	}
	s.Source = ""
	return &s, nil
}

// CopyKey is the copy's key, as its record keeps it.
func (s *Space) CopyKey() workspace.CopyKey {
	k, _ := workspace.ParseKey(s.Key)
	return k
}

// LoadID is Load by the space's id: a session's workspace names its space
// by id, not by its folder on the runner.
func LoadID(workdir, id string) (*Space, error) {
	if !spaceName.MatchString(id) {
		return nil, ErrNoSpace
	}
	return Load(workdir, filepath.Join(workdir, id))
}

// folderRef is package folders' reference of a path: fld_ and 16 hex digits
// of the SHA-256 of the cleaned path. A space made before references kept
// the path; its reference is the same one the connector gives that path.
func folderRef(path string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(path)))
	return "fld_" + hex.EncodeToString(sum[:8])
}

// Remount mounts s's copy again where its backend mounts one (overlay) and
// it is not mounted, as after a runner restarted. A job that reads the
// copy without a checkpoint, such as a review of a session's work, needs
// it.
func Remount(s *Space) error {
	if s.Backend != Overlay {
		return nil
	}
	return remount(s)
}

// Close removes s with its own backend, or a worktree an older version made.
func Close(s *Space) error {
	// The copy's temps outside the workdir go first, while the job that
	// closes it holds its lock and its record is still there.
	if err := ClearKeyTemps(s.TempRoots, s.CopyKey()); err != nil {
		return err
	}
	if Retired(s) {
		return closeRetiredGit(s)
	}
	b, ok := Get(s.Backend)
	if !ok {
		return errors.New("isolation: unknown backend")
	}
	return b.Close(s)
}

// spaceID is the first folder of dir under workdir.
func spaceID(workdir, dir string) (string, error) {
	rel, err := filepath.Rel(workdir, dir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", ErrOutside
	}
	id, _, _ := strings.Cut(rel, string(filepath.Separator))
	if !spaceName.MatchString(id) {
		return "", ErrOutside
	}
	return id, nil
}

// spaceName is a space's id: a job id. It never starts with a dot.
var spaceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// save writes s's record.
func (s *Space) save() error {
	if err := os.MkdirAll(s.state(), 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(s)
	return writeFileAtomic(filepath.Join(s.state(), "space.json"), b)
}

// writeFileAtomic writes b to p by rename, so a crash never leaves half a
// file.
func writeFileAtomic(p string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(p), ".tmp-")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}

// refusedHoldsWorkdir: the copy would be made inside the folder it copies.
const refusedHoldsWorkdir = "the folder holds AgentBus's data folder, so it cannot be copied into it; " +
	"pick a folder inside it, or start the session with isolate false to use the folder as it is"

// holds says whether folder is workdir or a folder above it, once every
// symlink is resolved. workdir need not exist yet.
func holds(folder, workdir string) bool {
	f, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return false
	}
	w := filepath.Clean(workdir)
	// The nearest folder of workdir that exists, resolved, then the rest.
	rest := ""
	for {
		if real, err := filepath.EvalSymlinks(w); err == nil {
			w = filepath.Join(real, rest)
			break
		}
		parent := filepath.Dir(w)
		if parent == w {
			break
		}
		rest = filepath.Join(filepath.Base(w), rest)
		w = parent
	}
	rel, err := filepath.Rel(f, w)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// ctxOf is r's context, or one that never ends.
func ctxOf(r Request) context.Context {
	if r.Ctx != nil {
		if r.HoldCopy {
			return context.WithValue(r.Ctx, holdCopy{}, true)
		}
		return r.Ctx
	}
	return context.Background()
}

// holdCopy marks a context whose copy waits after its first file until the
// context ends (Request.HoldCopy).
type holdCopy struct{}

// checkOpen checks what every backend's Open needs.
func checkOpen(r Request) error {
	if r.Workdir == "" || !filepath.IsAbs(r.Workdir) {
		return errors.New("isolation: the workdir must be an absolute path")
	}
	if !spaceName.MatchString(r.ID) {
		return errors.New("isolation: the space id is letters, digits, _ and -")
	}
	return nil
}
