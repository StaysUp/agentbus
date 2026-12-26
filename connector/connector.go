// Package connector is the folder side: the one part of AgentBus that reads
// and writes the person's folder. It holds the folders of one machine
// (package folders), checks and registers a folder a person typed, puts a
// session's changes into one when the person applies them, and lends the
// runner the base content of a file its copy no longer has.
//
// Since 0.5 it is no program of its own: the runner of the machine does its
// jobs (package runner, Config.FolderSide), so one program runs on each
// machine. The package keeps its name. An apply reads the files a turn
// wrote from the control plane's blob store, where the runner put them; in
// agentbus up the store is the control plane's own on the same disk, and
// nothing is sent over HTTP.
//
// Control packages never import it (cmd/agentbus/layers_test.go).
package connector

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/staysup/agentbus/blobs"
	"github.com/staysup/agentbus/folders"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/workspace"
)

// Connector is one machine's folder side.
type Connector struct {
	// Folders are the folders it owns.
	Folders *folders.Registry
	// Store is where it keeps blobs: the control plane's own store in
	// agentbus up, its own otherwise.
	Store *blobs.Store
	// Remote is the control plane's store when it is not Store: blobs
	// go there after Store, and are read from there into Store.
	Remote interface {
		blobs.Source
		blobs.Sink
	}
	// State is the connector's own folder: what each folder's last
	// snapshot found, so the next hashes only what changed.
	State string
	// Link clones a file to a new path where the disk can, for a blob kept
	// in Store: no bytes copied. Nil copies.
	Link func(src, dst string) error
	// Prepare, when not nil, readies a folder before it is read or
	// written: a folder inside a runner's overlay copy on this machine is
	// mounted again there (agentbus up wires it).
	Prepare func(path string) error
}

// Taken is a snapshot the connector took.
type Taken struct {
	ID    string `json:"id"`              // the snapshot id: its top content tree
	Times string `json:"times,omitempty"` // the blob of its files' times (workspace.FormatTimes)
	Files int    `json:"files"`
	// Git is the content tree of the folder's .git folder, when it has
	// one: carried beside the snapshot so git works in a copy built from
	// it, and never part of its id, as a checkpoint never holds .git.
	Git string `json:"git,omitempty"`
	// Opaque are the folders the snapshot could not list, by slash path:
	// left out of it, with all they hold. A copy built from it leaves them
	// out of every checkpoint, as a copy made from the folder itself does.
	Opaque []string `json:"opaque,omitempty"`
}

// Errors, in fixed wording for the person: none names a path.
var (
	ErrUnknown   = errors.New("this machine does not hold the folder")
	ErrNotFolder = errors.New("the folder is not an existing directory")
	ErrNoAccess  = errors.New("the folder cannot be opened: permission denied")
	ErrTooMany   = errors.New("the folder has more files than a snapshot holds")
	ErrChanged   = errors.New("the folder changed while its snapshot was taken; send the turn again")
)

// locks keeps one snapshot or apply of a folder at a time.
var locks sync.Map // ref -> *sync.Mutex

func lockRef(ref string) func() {
	m, _ := locks.LoadOrStore(ref, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func (c *Connector) path(ref string) (string, error) {
	p, ok := c.Folders.Path(ref)
	if !ok {
		return "", ErrUnknown
	}
	if c.Prepare != nil {
		if err := c.Prepare(p); err != nil {
			return "", ErrNotFolder
		}
	}
	if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
		return "", notOpened(err)
	}
	return p, nil
}

// notOpened is why a folder could not be opened, in fixed wording: err itself
// names its path on this machine.
func notOpened(err error) error {
	if errors.Is(err, fs.ErrPermission) {
		return ErrNoAccess
	}
	return ErrNotFolder
}

// Snapshot takes a snapshot of the folder ref: every file hashed (but one
// with the size, time and mode the folder's last snapshot saw, which keeps
// that hash), every file and content tree kept as a blob, in Store and in
// Remote. It answers the snapshot id.
func (c *Connector) Snapshot(ctx context.Context, ref string) (Taken, error) {
	defer lockRef(ref)()
	dir, err := c.path(ref)
	if err != nil {
		return Taken{}, err
	}
	prev := c.lastSnapshot(ref)
	snap, err := workspace.WalkParallel(dir, prev, hashUntil(ctx), 0)
	if err := ctx.Err(); err != nil {
		return Taken{}, err
	}
	var opaque []string
	if nl := (*workspace.NotListed)(nil); errors.As(err, &nl) {
		// The person's folder may hold a folder this process cannot list (a
		// container's data, another user's). The snapshot leaves it out, as
		// it leaves out a file it cannot read, and names it, so a copy made
		// from it leaves it out of every checkpoint too.
		opaque, err = nl.Folders, nil
	}
	if err != nil {
		return Taken{}, ErrNotFolder
	}
	if snap.Truncated() {
		return Taken{}, ErrTooMany
	}
	root, trees, ok := workspace.ContentTrees(snap)
	if !ok {
		return Taken{}, ErrChanged
	}
	hashes, err := c.keepFiles(ctx, dir, snap)
	if err != nil {
		return Taken{}, err
	}
	for h, b := range trees {
		if _, err := c.Store.PutBytes(b); err != nil {
			return Taken{}, err
		}
		hashes = append(hashes, h)
	}
	times, err := c.Store.PutBytes(workspace.FormatTimes(snap))
	if err != nil {
		return Taken{}, err
	}
	hashes = append(hashes, times)
	gitTree := ""
	if fi, err := os.Lstat(filepath.Join(dir, ".git")); err == nil && fi.IsDir() {
		h, more, err := c.keepTree(ctx, filepath.Join(dir, ".git"))
		if err != nil {
			return Taken{}, err
		}
		gitTree, hashes = h, append(hashes, more...)
	}
	if c.Remote != nil {
		if err := blobs.Copy(ctx, c.Store, c.Remote, hashes); err != nil {
			return Taken{}, err
		}
	}
	c.keepSnapshot(ref, snap)
	return Taken{ID: root, Times: times, Files: snap.Len(), Git: gitTree, Opaque: opaque}, nil
}

// keepTree keeps every file under dir, and its content trees, in Store, and
// answers its top tree and every blob it names.
func (c *Connector) keepTree(ctx context.Context, dir string) (string, []string, error) {
	snap, err := workspace.WalkParallel(dir, nil, hashUntil(ctx), 0)
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	if errors.Is(err, workspace.ErrNotListed) {
		err = nil // as in Snapshot
	}
	if err != nil || snap.Truncated() {
		return "", nil, ErrTooMany
	}
	root, trees, ok := workspace.ContentTrees(snap)
	if !ok {
		return "", nil, ErrChanged
	}
	hashes, err := c.keepFiles(ctx, dir, snap)
	if err != nil {
		return "", nil, err
	}
	for h, b := range trees {
		if _, err := c.Store.PutBytes(b); err != nil {
			return "", nil, err
		}
		hashes = append(hashes, h)
	}
	return root, hashes, nil
}

// keepWorkers is how many files keepFiles keeps at once: each is a clone
// and a read, so one at a time leaves the disk mostly idle.
const keepWorkers = 8

// keepFiles keeps every file of snap, read under dir, in Store, and answers
// their hashes in path order. A file no longer as the walk saw it is
// ErrChanged.
func (c *Connector) keepFiles(ctx context.Context, dir string, snap *workspace.Snapshot) ([]string, error) {
	paths := snap.Paths()
	hashes := make([]string, len(paths))
	var (
		wg    sync.WaitGroup
		once  sync.Once
		first error
		bad   atomic.Bool
	)
	next := make(chan int)
	for range keepWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				if err := c.keepFile(dir, paths[i], snap); err != nil {
					once.Do(func() { first = err; bad.Store(true) })
				}
			}
		}()
	}
	for i, rel := range paths {
		f, _ := snap.File(rel)
		hashes[i] = f.Hash
		if ctx.Err() != nil || bad.Load() {
			break
		}
		next <- i
	}
	close(next)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if first != nil {
		return nil, first
	}
	return hashes, nil
}

// keepFile keeps the file rel of snap, read under dir, in Store.
func (c *Connector) keepFile(dir, rel string, snap *workspace.Snapshot) error {
	f, _ := snap.File(rel)
	if c.Store.Held(f.Hash) {
		return nil
	}
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if f.Mode&fs.ModeSymlink != 0 {
		target, err := os.Readlink(p)
		if err != nil {
			return ErrChanged
		}
		if h, err := c.Store.PutBytes(workspace.LinkContent(target)); err != nil || h != f.Hash {
			return ErrChanged
		}
		return nil
	}
	if _, err := c.Store.PutFile(p, f.Hash, c.Link); err != nil {
		if errors.Is(err, blobs.ErrBadHash) || errors.Is(err, fs.ErrNotExist) {
			return ErrChanged
		}
		return err
	}
	return nil
}

// hashUntil hashes as workspace.Walk does until ctx ends, and then hashes
// no more: the walk ends at once, and its caller sees ctx's end.
func hashUntil(ctx context.Context) workspace.Hasher {
	return func(rt *os.Root, rel string, info fs.FileInfo) (string, error) {
		return workspace.HashIn(ctx, rt, rel, info)
	}
}

func (c *Connector) snapFile(ref string) string {
	return filepath.Join(c.State, "snapshots", ref+".json")
}

// lastSnapshot is what the folder's last snapshot found, or nil.
func (c *Connector) lastSnapshot(ref string) *workspace.Snapshot {
	if c.State == "" {
		return nil
	}
	b, err := os.ReadFile(c.snapFile(ref))
	if err != nil {
		return nil
	}
	var s workspace.Snapshot
	if json.Unmarshal(b, &s) != nil {
		return nil
	}
	return &s
}

func (c *Connector) keepSnapshot(ref string, s *workspace.Snapshot) {
	if c.State == "" {
		return
	}
	b, err := json.Marshal(s)
	if err != nil {
		return
	}
	p := c.snapFile(ref)
	if os.MkdirAll(filepath.Dir(p), 0o700) != nil {
		return
	}
	tmp := p + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, p)
	}
}

// Lend opens the file rel of the folder ref while it is a regular file that
// asBase says is the Base's f, for a Base that began reading the folder at
// taken (isolation.Lender).
func (c *Connector) Lend(ref, rel string, f workspace.File, taken int64) (io.ReadCloser, func() bool, bool) {
	dir, err := c.path(ref)
	if err != nil || !f.Mode.IsRegular() {
		return nil, nil, false
	}
	rt, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, false
	}
	name := filepath.FromSlash(rel)
	// same opens the folder again, so it can be asked after the reader is
	// closed.
	same := func() bool {
		r2, err := os.OpenRoot(dir)
		if err != nil {
			return false
		}
		defer r2.Close()
		return asBase(r2, name, f, taken)
	}
	if !same() {
		rt.Close()
		return nil, nil, false
	}
	file, err := rt.Open(name)
	if err != nil {
		rt.Close()
		return nil, nil, false
	}
	return &lent{File: file, rt: rt}, same, true
}

type lent struct {
	*os.File
	rt *os.Root
}

func (l *lent) Close() error {
	err := l.File.Close()
	l.rt.Close()
	return err
}

// Applied is what an apply changed in the folder.
type Applied struct {
	// Files were written or removed, sorted.
	Files []string `json:"files"`
	// Refused, with ErrPartial: the file that stopped the apply part way,
	// found changed just before its own write (Files were written before it).
	Refused *ConflictFile `json:"refused,omitempty"`
	// Reason and StoppedAt, with ErrPartial: why the apply stopped
	// (queue.ApplyReason words) and the path it stopped at, when one did.
	Reason    string `json:"reason,omitempty"`
	StoppedAt string `json:"stopped_at,omitempty"`
}

// WriteError ends an apply that could not put its first file in place, or
// could not stage its files: no file was written, though a folder made for
// one may be left. Reason says why, from the
// error's type (reasonOf); Path is the file it stopped at, when one did.
type WriteError struct {
	Reason string
	Path   string
}

func (e *WriteError) Error() string { return "connector: the folder cannot be written" }

// reasonOf is why err stopped an apply, as one queue.ApplyReason word, from
// its type only. dir, when set, is the folder written: a file found missing
// while the folder itself is gone is the folder missing.
func reasonOf(dir string, err error) string {
	var cf *Conflict
	var we *WriteError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &cf):
		return queue.ApplyConflicted
	case errors.As(err, &we):
		return we.Reason
	case errors.Is(err, ErrStopped), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return queue.ApplyStopped
	case errors.Is(err, ErrChangeset), errors.Is(err, ErrTruncated):
		return queue.ApplyChangesUnavailable
	case errors.Is(err, ErrUnknown), errors.Is(err, ErrNotFolder):
		return queue.ApplyFolderMissing
	case errors.Is(err, syscall.EXDEV):
		return queue.ApplyOtherFilesystem
	case errors.Is(err, ErrNoAccess), errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EROFS):
		return queue.ApplyNotWritable
	}
	if dir != "" && (errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)) {
		if fi, serr := os.Stat(dir); serr != nil || !fi.IsDir() {
			return queue.ApplyFolderMissing
		}
	}
	return queue.ApplyWriteFailed
}

// stageError is why the file rel could not be staged for the folder dir: a
// stop, or changes that cannot be read, as they are; any other failure is one
// to write, a *WriteError naming rel.
func stageError(dir, rel string, err error) error {
	switch reason := reasonOf(dir, err); reason {
	case queue.ApplyStopped, queue.ApplyChangesUnavailable:
		return err
	default:
		return &WriteError{Reason: reason, Path: rel}
	}
}

// Conflict refuses an apply: these files of the folder are neither as the
// changes start from nor as they end. Nothing was written.
type Conflict struct {
	Files []ConflictFile `json:"files"`
}

// ConflictFile is one file an apply would not overwrite, and why.
type ConflictFile struct {
	Path string `json:"path"`
	Why  string `json:"why"`
}

func (c *Conflict) Error() string {
	paths := make([]string, len(c.Files))
	for i, f := range c.Files {
		paths[i] = f.Path
	}
	return fmt.Sprintf("apply refused: %d file(s) in your folder changed since the checkpoint: %s",
		len(c.Files), strings.Join(paths, ", "))
}

// Why a file conflicts, in the refusal.
const (
	WhyChanged = "changed in your folder since the checkpoint"
	WhyAdded   = "added in your folder since the checkpoint"
	WhyRemoved = "removed from your folder since the checkpoint"
	WhyNotFile = "is a folder or cannot be read in your folder"
	// WhyNoFolder: the file's own folder, or one above it, is no folder.
	WhyNoFolder = "belongs in a folder that is a file or a link in your folder"
	// WhyMarkers: a merge left both sides in the file between conflict
	// markers, and they are still there.
	WhyMarkers = "still holds conflict markers from the merge; ask the agent to finish combining it"
	// WhyLeft: an update could not make the path as its merge has it (a
	// folder was in the way, it changed while the update wrote), and the
	// copy still holds what the update left there.
	WhyLeft = "is as an update of the copy left it, not combined with your folder; ask the agent to finish combining it"
	// WhyLinked: only the file's mode changes, and it has other names in the
	// folder (hard links), so it is replaced at its name; but an extended
	// attribute of it could not be carried to the new file. A chmod would
	// change the other names too; the new file would lose the attribute.
	WhyLinked = "has other names in your folder (hard links) and an extended attribute the apply cannot carry, so its mode cannot change at this name alone; change its mode in your folder"
	// WhyBeside: a session in several folders made a file beside them, at
	// the top of its copy, which none of the folders holds.
	WhyBeside = "is beside the folders, in none of them; ask the agent to move it into a folder, or discard it"
)

// More apply refusals, in fixed wording.
var (
	ErrTruncated = errors.New("the copy had more files than a checkpoint holds, so its changes cannot be applied")
	ErrChangeset = errors.New("the turn's changes could not be read from the control plane's store")
	ErrPartial   = errors.New("the changes could not all be written to your folder; files lists those that were")
	// ErrStopped: the apply was stopped as it began to put files in place,
	// before the first was.
	ErrStopped = errors.New("connector: the apply was stopped")
)

// MaxChangeset bounds a changeset blob.
const MaxChangeset = 256 << 20

// applyMu keeps one apply at a time in this process, whatever folder it
// writes: two folders, one inside the other, must not both pass the
// conflict check and then write over each other. A preview does not take it.
var applyMu sync.Mutex

// Apply makes the folder ref as the changeset to holds it, from as the
// changeset from holds it ("" is the copy's base): every file the two
// differ on. It is all or nothing for conflicts: each file must be as at
// from, or already as at to; any other refuses the whole apply with a
// *Conflict, and nothing is written. What the folder holds at a path is what
// a checkpoint would list there (lookup). Then every new file is written out
// of sight (staged) before any is put in place, so a file that cannot be read
// from the store writes nothing either. After staging, each file to write or
// remove is looked at again before the first is put in place: one changed
// meanwhile refuses the apply as the check would have. Only a failure, or a
// stop, while files are put in place leaves some written; ErrPartial says
// so, and Applied lists them.
func (c *Connector) Apply(ctx context.Context, ref, from, to string) (Applied, error) {
	return c.ApplyPlaces(ctx, []workspace.Place{{Ref: ref}}, from, to, false)
}

// ApplyPlaces is Apply for a workspace's folders: each place's part of the
// changesets (its files, under its name) into its folder. Conflicts are checked
// in every folder before any is written, and a conflict in one refuses the
// whole apply, so a turn's changes across folders land together or not at all.
// It is still not one write across folders on disk: a failure while files are
// put in place in one folder, after another was written, is ErrPartial, with
// the files written. Paths in what it answers are the changesets' own, each
// starting with its folder's name.
func (c *Connector) ApplyPlaces(ctx context.Context, places []workspace.Place, from, to string, checkMarkers bool, left ...queue.LeftFile) (Applied, error) {
	applyMu.Lock()
	defer applyMu.Unlock()
	csFrom, csTo, err := c.changesets(ctx, from, to)
	if err != nil {
		return Applied{}, err
	}
	held, err := stillLeft(csFrom, csTo, left)
	if err != nil {
		return Applied{}, err
	}
	if len(places) > 1 || len(held) > 0 {
		// Every folder's conflicts, before any folder is written. One folder needs
		// no first pass: its own apply checks every file before it writes one.
		// A path an update left refuses the apply as a file with markers
		// does, and the first pass names every other conflict with it.
		all := Conflict{Files: held}
		if len(places) > 1 {
			out, err := beside(csFrom, csTo, places)
			if err != nil {
				return Applied{}, err
			}
			all.Files = append(all.Files, out...)
		}
		for _, p := range places {
			_, _, err := c.apply(ctx, p.Ref, csFrom.Under(p), csTo.Under(p), checkOnly, checkMarkers)
			var cf *Conflict
			switch {
			case errors.As(err, &cf):
				for _, f := range cf.Files {
					if !isLeft(held, p.Prefix()+f.Path) {
						all.Files = append(all.Files, ConflictFile{p.Prefix() + f.Path, f.Why})
					}
				}
			case err != nil:
				return Applied{}, err
			}
		}
		if len(all.Files) > 0 {
			sort.Slice(all.Files, func(i, j int) bool { return all.Files[i].Path < all.Files[j].Path })
			return Applied{}, &all
		}
	}
	out := Applied{Files: []string{}}
	for _, p := range places {
		done, _, err := c.apply(ctx, p.Ref, csFrom.Under(p), csTo.Under(p), writeFiles, checkMarkers)
		for _, f := range done.Files {
			out.Files = append(out.Files, p.Prefix()+f)
		}
		if done.Refused != nil {
			out.Refused = &ConflictFile{p.Prefix() + done.Refused.Path, done.Refused.Why}
		}
		out.Reason = done.Reason
		if done.StoppedAt != "" {
			out.StoppedAt = p.Prefix() + done.StoppedAt
		}
		if err != nil {
			sort.Strings(out.Files)
			var cf *Conflict
			if errors.As(err, &cf) {
				for i := range cf.Files {
					cf.Files[i].Path = p.Prefix() + cf.Files[i].Path
				}
			}
			var we *WriteError
			if errors.As(err, &we) && we.Path != "" {
				we.Path = p.Prefix() + we.Path
			}
			if len(out.Files) > 0 && !errors.Is(err, ErrPartial) {
				// An earlier folder was written: say so, as a partial apply,
				// with why this one stopped.
				out.Reason = reasonOf("", err)
				switch {
				case cf != nil && len(cf.Files) > 0:
					out.Refused = &cf.Files[0]
					out.StoppedAt = cf.Files[0].Path
				case we != nil:
					out.StoppedAt = we.Path
				}
				return out, ErrPartial
			}
			return out, err
		}
	}
	sort.Strings(out.Files)
	return out, nil
}

// Preview is Apply's dry run, by the same code up to the point where Apply
// would write: each file Apply would write or remove, and each file that
// would refuse it, with its change and its diff against the folder now.
// Conflicts are in the preview, not an error. It writes nothing in the
// folder; it may fetch the small files it shows into this machine's store.
func (c *Connector) Preview(ctx context.Context, ref, from, to string) (queue.PreviewResult, error) {
	return c.PreviewPlaces(ctx, []workspace.Place{{Ref: ref}}, from, to, false)
}

// PreviewPlaces is ApplyPlaces' dry run: each folder's preview, its paths
// under the folder's name, as one.
func (c *Connector) PreviewPlaces(ctx context.Context, places []workspace.Place, from, to string, checkMarkers bool, left ...queue.LeftFile) (queue.PreviewResult, error) {
	csFrom, csTo, err := c.changesets(ctx, from, to)
	if err != nil {
		return queue.PreviewResult{}, err
	}
	held, err := stillLeft(csFrom, csTo, left)
	if err != nil {
		return queue.PreviewResult{}, err
	}
	out := queue.PreviewResult{Files: []queue.PreviewFile{}}
	for _, f := range held {
		out.Conflicts = append(out.Conflicts, queue.ApplyConflict{Path: f.Path, Why: f.Why, Markers: true})
	}
	if len(places) > 1 {
		steps, err := workspace.Between(csFrom, csTo)
		if err != nil {
			return queue.PreviewResult{}, ErrChangeset
		}
		for _, st := range steps {
			if inPlace(st.Path, places) {
				continue
			}
			change := "modified"
			switch {
			case st.From == nil:
				change = "added"
			case st.To == nil:
				change = "deleted"
			}
			out.Files = append(out.Files, queue.PreviewFile{Path: st.Path, Change: change})
			out.Conflicts = append(out.Conflicts, queue.ApplyConflict{Path: st.Path, Why: WhyBeside})
			out.Count++
		}
	}
	for _, p := range places {
		_, one, err := c.apply(ctx, p.Ref, csFrom.Under(p), csTo.Under(p), dryRun, checkMarkers)
		if err != nil {
			return queue.PreviewResult{}, err
		}
		for _, f := range one.Files {
			f.Path = p.Prefix() + f.Path
			out.Files = append(out.Files, f)
		}
		for _, f := range one.Conflicts {
			f.Path = p.Prefix() + f.Path
			if !isLeft(held, f.Path) {
				out.Conflicts = append(out.Conflicts, f)
			}
		}
		out.Count += one.Count
		out.Truncated = out.Truncated || one.Truncated
		out.DiffsCut = out.DiffsCut || one.DiffsCut
		if out.DiffsWhy == "" {
			out.DiffsWhy = one.DiffsWhy
		}
	}
	sort.Slice(out.Files, func(i, j int) bool { return out.Files[i].Path < out.Files[j].Path })
	sort.Slice(out.Conflicts, func(i, j int) bool { return out.Conflicts[i].Path < out.Conflicts[j].Path })
	return out, nil
}

// stillLeft are the paths of left an apply from csFrom to csTo would write
// or remove while the copy still holds what an update left there: the file
// with that content, or no file where it held none. Each refuses the apply
// (WhyLeft), by the check that refuses a file with a merge's markers: the
// difference at that path is the update's, not the session's own work. A
// path a turn changed since no longer holds it, and is applied.
func stillLeft(csFrom, csTo *workspace.Changeset, left []queue.LeftFile) ([]ConflictFile, error) {
	if len(left) == 0 {
		return nil, nil
	}
	steps, err := workspace.Between(csFrom, csTo)
	if err != nil {
		return nil, ErrChangeset
	}
	as := map[string]string{}
	for _, l := range left {
		as[l.Path] = l.Hash
	}
	var out []ConflictFile
	for _, st := range steps {
		h, ok := as[st.Path]
		if !ok {
			continue
		}
		if (st.To == nil && h == "") || (st.To != nil && h != "" && st.To.Hash == h) {
			out = append(out, ConflictFile{st.Path, WhyLeft})
		}
	}
	return out, nil
}

// isLeft says path is one of held.
func isLeft(held []ConflictFile, path string) bool {
	for _, f := range held {
		if f.Path == path {
			return true
		}
	}
	return false
}

// beside are the files the changesets change outside every place: files a
// turn put at the top of a copy of several folders, beside them, which no
// folder holds. Each refuses the apply, as a conflict does, so nothing a turn
// made is dropped without a word.
func beside(csFrom, csTo *workspace.Changeset, places []workspace.Place) ([]ConflictFile, error) {
	steps, err := workspace.Between(csFrom, csTo)
	if err != nil {
		return nil, ErrChangeset
	}
	var out []ConflictFile
	for _, st := range steps {
		if !inPlace(st.Path, places) {
			out = append(out, ConflictFile{st.Path, WhyBeside})
		}
	}
	return out, nil
}

// inPlace says whether a changeset's path is inside one of places.
func inPlace(path string, places []workspace.Place) bool {
	for _, p := range places {
		if pre := p.Prefix(); strings.HasPrefix(path, pre) && len(path) > len(pre) {
			return true
		}
	}
	return false
}

// changesets reads the changesets an apply goes from ("" is the copy's base)
// and to.
func (c *Connector) changesets(ctx context.Context, from, to string) (csFrom, csTo *workspace.Changeset, err error) {
	if from != "" {
		if csFrom, err = c.changeset(ctx, from); err != nil {
			return nil, nil, err
		}
	}
	if csTo, err = c.changeset(ctx, to); err != nil {
		return nil, nil, err
	}
	return csFrom, csTo, nil
}

// How far apply goes: writeFiles puts the files in place; dryRun stops after the
// conflict check and answers the preview; checkOnly stops there too and
// answers only the conflicts, as the *Conflict a write would refuse with.
type applyMode int

const (
	writeFiles applyMode = iota
	dryRun
	checkOnly
)

// apply is one folder's part of an apply, or its preview: the changesets from
// and to, already read. A dry run or a check stops after the conflict check,
// before anything is staged or written. A write runs under applyMu, which the
// caller holds; a dry run writes nothing, so it keeps no other apply out: one
// into a folder inside this one may run meanwhile, and the preview shows the
// folder as it read it. With checkMarkers (a merge left conflict markers in the
// copy), a file to write that still holds them (workspace.HasMergeMarkers) is a
// conflict (WhyMarkers), never written: the agent has not combined it.
func (c *Connector) apply(ctx context.Context, ref string, csFrom, csTo *workspace.Changeset, mode applyMode, checkMarkers bool) (Applied, queue.PreviewResult, error) {
	defer lockRef(ref)()
	dir, err := c.path(ref)
	if err != nil {
		return Applied{}, queue.PreviewResult{}, err
	}
	return c.applyDir(ctx, dir, csFrom, csTo, mode, checkMarkers)
}

// ApplyChangesIn is Apply's writer for any folder dir: it makes dir as csTo
// holds it, from as csFrom holds it (nil: the base), with every guarantee
// Apply gives (each file checked against from, or already as at to, before
// any is written, and a refusal is a *Conflict naming each file and why;
// every write through dir as a root; names that differ only in case or
// Unicode form taken as the disk takes them; every file staged whole before
// any is put in place). The file blobs come from c.Store, and c.Remote when
// set. Nothing in it needs dir to be one of c.Folders: package isolation
// writes a merge into a session's copy with it, while the session's turn
// runs. It runs under the same lock as every apply in this process.
func (c *Connector) ApplyChangesIn(ctx context.Context, dir string, csFrom, csTo *workspace.Changeset) (Applied, error) {
	applyMu.Lock()
	defer applyMu.Unlock()
	defer lockRef("dir:" + dir)()
	done, _, err := c.applyDir(ctx, dir, csFrom, csTo, writeFiles, false)
	return done, err
}

// applyDir is apply into the folder dir, found and locked by the caller.
func (c *Connector) applyDir(ctx context.Context, dir string, csFrom, csTo *workspace.Changeset, mode applyMode, checkMarkers bool) (Applied, queue.PreviewResult, error) {
	var none queue.PreviewResult
	dry := mode != writeFiles
	if csTo.Truncated || (csFrom != nil && csFrom.Truncated) {
		return Applied{}, none, ErrTruncated
	}
	steps, err := workspace.Between(csFrom, csTo)
	if err != nil {
		return Applied{}, none, ErrChangeset
	}
	// Every write goes through the folder as a root, so no symbolic link in
	// it can take a write outside it.
	rt, err := os.OpenRoot(dir)
	if err != nil {
		return Applied{}, none, notOpened(err)
	}
	defer rt.Close()
	type op struct {
		rel string
		to  *workspace.File
		// chmod: the folder already holds to's bytes at rel, and only the
		// mode changes. A file with one name is chmod'ed, which keeps all it
		// holds; one with other names in the folder is replaced at rel by a
		// copy staged from the folder's own (stageOwn), so they keep their
		// mode (#215).
		chmod      bool
		staged     string
		removeOnly bool
		respelt    string // the path removed that rel spells in another way
		// What the conflict check found, for the look again before any
		// write: the step, whether a file stood there, its stat and, when
		// the check read it, its hash.
		step  workspace.Step
		there bool
		seen  fs.FileInfo
		hash  string
	}
	var ops []*op
	var conflict Conflict
	// The look again measures from here, before the first file is read: what
	// is written in the folder after this has a change time of this or later.
	began := time.Now().UnixNano()
	look := newLookup(rt, steps)
	// shown, for a dry run: each file an op or a conflict names, and the
	// folder's file at that path as the check found it.
	var shown []shownFile
	for _, st := range steps {
		nops, nconf := len(ops), len(conflict.Files)
		name := filepath.FromSlash(st.Path)
		fa, fb := st.From, st.To
		there, respelt, why := look.at(st)
		var seen fs.FileInfo
		if there {
			seen, _ = rt.Lstat(name)
		}
		// A file the base recorded without a hash is as the base saw it
		// when nothing about it changed since the base began reading the
		// folder (asBase): it is as at from, without reading it. Any other
		// is read, and one the base left unhashed then cannot be shown to
		// be as at from, so it refuses the apply as changed.
		if there && fa != nil && fa.Hash == "" && asBase(rt, name, *fa, csTo.BaseTaken) {
			o := &op{rel: st.Path, to: fb, removeOnly: fb == nil, step: st, there: there, seen: seen}
			// One touched since the check began may be written again with its
			// stat as it is, so it is read now: the look again has no other
			// record of what it held. A dry run or a check stops before the
			// look again, so it reads nothing.
			if !dry && (seen == nil || !workspace.Keeps(*fa, seen, began)) {
				o.hash, _, _, _ = hashIn(rt, name)
			}
			// Only the mode may change: the same size, both regular. The
			// file is read, and when it holds to's bytes it is a change of
			// mode only (chmod), never a new file that would lose its
			// extended attributes; the preview then shows no diff.
			same := false
			if fb != nil && fa.Mode.IsRegular() && fb.Mode.IsRegular() && fa.Size == fb.Size && fa.Mode != fb.Mode {
				if o.hash == "" {
					o.hash, _, _, _ = hashIn(rt, name)
				}
				same = o.hash == fb.Hash
				o.chmod = same
			}
			ops = append(ops, o)
			shown = append(shown, shownFile{rel: st.Path, to: fb, exists: true, mode: fa.Mode, same: same})
			continue
		}
		var cur string
		var mode fs.FileMode
		var exists bool
		if there {
			var err error
			if cur, mode, exists, err = hashIn(rt, name); err != nil {
				why = WhyNotFile
			}
		}
		// The same content is the same file only as the same kind: a
		// regular file holding "link:x" is not the link to x. And a file is a
		// state only with that state's mode too — one chmod'ed since the base
		// is not what the base recorded, as a changed file is not. A link's
		// mode bits are the machine's, so its kind is all that compares.
		contentIs := func(f *workspace.File) bool {
			return f != nil && exists && cur == f.Hash && mode&fs.ModeSymlink == f.Mode&fs.ModeSymlink
		}
		is := func(f *workspace.File) bool {
			return contentIs(f) && (!mode.IsRegular() || mode == f.Mode)
		}
		switch {
		case why != "":
			conflict.Files = append(conflict.Files, ConflictFile{st.Path, why})
		case contentIs(fb):
			switch {
			case !mode.IsRegular() || mode == fb.Mode:
				// The target is already there, mode and all.
			case is(fa):
				ops = append(ops, &op{rel: st.Path, to: fb, chmod: true})
			default:
				conflict.Files = append(conflict.Files, ConflictFile{st.Path, WhyChanged})
			}
		case fb == nil && !exists:
		case is(fa), fa == nil && !exists:
			ops = append(ops, &op{rel: st.Path, to: fb, removeOnly: fb == nil, respelt: respelt})
		case fa == nil:
			conflict.Files = append(conflict.Files, ConflictFile{st.Path, WhyAdded})
		case !exists:
			conflict.Files = append(conflict.Files, ConflictFile{st.Path, WhyRemoved})
		default:
			conflict.Files = append(conflict.Files, ConflictFile{st.Path, WhyChanged})
		}
		if len(ops) > nops {
			o := ops[len(ops)-1]
			o.step, o.there, o.seen, o.hash = st, there, seen, cur
		}
		if len(ops) > nops || len(conflict.Files) > nconf {
			shown = append(shown, shownFile{rel: st.Path, to: fb, exists: exists || why == WhyNotFile, mode: mode, unread: why == WhyNotFile,
				same: why == "" && contentIs(fb)})
		}
	}
	// While a merge's markers may be in the copy, every file to write is read
	// for them, whatever its path: a rename or a later update cannot carry one
	// past this check.
	kept := ops[:0]
	for _, o := range ops {
		if checkMarkers && o.to != nil && !o.chmod && o.to.Mode.IsRegular() {
			marked, err := c.hasMergeMarkers(ctx, o.to.Hash)
			if err != nil {
				return Applied{}, none, err
			}
			if marked {
				conflict.Files = append(conflict.Files, ConflictFile{o.rel, WhyMarkers})
				continue
			}
		}
		kept = append(kept, o)
	}
	ops = kept
	sort.Slice(conflict.Files, func(i, j int) bool { return conflict.Files[i].Path < conflict.Files[j].Path })
	if mode == checkOnly {
		if len(conflict.Files) > 0 {
			return Applied{}, none, &conflict
		}
		return Applied{}, none, nil
	}
	if dry {
		p, err := c.preview(ctx, rt, shown, conflict.Files)
		return Applied{}, p, err
	}
	if len(conflict.Files) > 0 {
		return Applied{}, none, &conflict
	}
	// Stage: every file to write, out of sight under one folder at the top.
	stage := ".agentbus-apply-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	staged := false
	defer func() {
		if staged {
			removeAllIn(rt, stage)
		}
	}()
	src := blobs.Local{Store: c.Store}
	if c.Remote != nil {
		src.From = c.Remote
		// Every file to write, fetched at once: few requests, not one each.
		var hs []string
		for _, o := range ops {
			if o.to != nil && !o.chmod {
				hs = append(hs, o.to.Hash)
			}
		}
		if err := src.Fetch(ctx, hs); err != nil {
			if err := ctx.Err(); err != nil {
				return Applied{}, none, err
			}
			return Applied{}, none, ErrChangeset
		}
	}
	for i, o := range ops {
		if err := ctx.Err(); err != nil {
			return Applied{}, none, err
		}
		if o.to == nil {
			continue
		}
		name := filepath.FromSlash(o.rel)
		if o.chmod {
			if fi, err := rt.Lstat(name); err != nil || !otherNames(fi) {
				continue // chmod'ed in place, below
			}
		}
		if !staged {
			if err := rt.Mkdir(stage, 0o700); err != nil {
				return Applied{}, none, &WriteError{Reason: reasonOf(dir, err)}
			}
			staged = true
		}
		o.staged = stage + string(filepath.Separator) + strconv.Itoa(i)
		if o.chmod {
			// A new file with the folder's bytes and the new mode, never a
			// chmod of the file there: its other names in the folder, which
			// the apply does not list, must not change (#215).
			why, err := stageOwn(rt, name, o.staged, *o.to)
			if err != nil {
				return Applied{}, none, stageError(dir, o.rel, err)
			}
			if why != "" {
				conflict.Files = append(conflict.Files, ConflictFile{o.rel, why})
			}
			continue
		}
		if err := c.stageFile(ctx, rt, src, o.staged, *o.to); err != nil {
			return Applied{}, none, stageError(dir, o.rel, err)
		}
	}
	if len(conflict.Files) > 0 {
		sort.Slice(conflict.Files, func(i, j int) bool { return conflict.Files[i].Path < conflict.Files[j].Path })
		return Applied{}, none, &conflict
	}
	// Put in place: every removal first, deepest first, so a file can take
	// the name of a folder the changes emptied; then every write, in path
	// order, so a folder is made before what goes in it. A folder emptied
	// stays, as before.
	if err := ctx.Err(); err != nil {
		return Applied{}, none, err // stopped before any file is put in place
	}
	// The folder may be written while the files are fetched and staged. Each
	// file to write or remove is looked at again, before the first is: one no
	// longer as the check found it, nor as the apply leaves it, refuses the
	// apply as the check would have, and nothing is written (#102).
	again := newLookup(rt, steps)
	for _, o := range ops {
		if err := ctx.Err(); err != nil {
			return Applied{}, none, err // stopped during the look again
		}
		if lookAgain != nil {
			lookAgain(o.rel)
		}
		if why, _ := changedSince(rt, again, o.step, o.there, o.seen, o.hash, began); why != "" {
			conflict.Files = append(conflict.Files, ConflictFile{o.rel, why})
		}
	}
	if len(conflict.Files) > 0 {
		sort.Slice(conflict.Files, func(i, j int) bool { return conflict.Files[i].Path < conflict.Files[j].Path })
		return Applied{}, none, &conflict
	}
	// The look again can read large files: a stop meanwhile still writes
	// nothing.
	if err := ctx.Err(); err != nil {
		return Applied{}, none, err
	}
	// The look just before each write takes the folders above the file anew,
	// and the names listed and the files found as they were before anything
	// is written.
	again.files()
	out := Applied{Files: []string{}}
	// A failure, or a stop, once files are in place ends the apply part way:
	// ErrPartial, with the files written, why (cause's reasonOf) and the
	// path it stopped at. One before the first file is in place wrote
	// nothing: a stop answers ErrStopped, and a failure a *WriteError, never
	// ErrPartial with no files.
	fail := func(cause error, rel string) (Applied, queue.PreviewResult, error) {
		reason := reasonOf(dir, cause)
		if len(out.Files) == 0 {
			if reason == queue.ApplyStopped {
				return Applied{}, none, ErrStopped
			}
			return Applied{}, none, &WriteError{Reason: reason, Path: rel}
		}
		sort.Strings(out.Files)
		out.Reason, out.StoppedAt = reason, rel
		return out, none, ErrPartial
	}
	// The rule of this last look: once the removals are done, nothing at a
	// path makes way, so whatever stands there was put there since and is in
	// the way (lookup.anew).
	//
	// Each file is also looked at once more just before its own write or
	// removal, so an edit saved while the look again read the files after
	// it is not written over either (review of the take-over of #107). A
	// change found before anything is written refuses the apply, nothing
	// written; one found after ends it part way, ErrPartial, the file named
	// in Refused. It looks the path up as the look again does, the folders
	// above it included, so a folder made a link meanwhile is refused, not
	// written through. A file it finds already as the apply leaves it is
	// left as it is, and not listed. One system call per file remains
	// between this look and the write, as with git checkout: no portable
	// compare-and-rename.
	refuse := func(o *op, why string) (Applied, queue.PreviewResult, error) {
		if len(out.Files) == 0 {
			return Applied{}, none, &Conflict{Files: []ConflictFile{{o.rel, why}}}
		}
		out.Refused = &ConflictFile{o.rel, why}
		sort.Strings(out.Files)
		out.Reason, out.StoppedAt = queue.ApplyConflicted, o.rel
		return out, none, ErrPartial
	}
	for i := len(ops) - 1; i >= 0; i-- {
		o := ops[i]
		if o.to != nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return fail(err, "")
		}
		if beforeWrite != nil {
			beforeWrite(o.rel)
		}
		why, done := changedSince(rt, again.anew(), o.step, o.there, o.seen, o.hash, began)
		if why != "" {
			return refuse(o, why)
		}
		if done {
			continue
		}
		name := filepath.FromSlash(o.rel)
		if err := rt.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fail(err, o.rel)
		}
		out.Files = append(out.Files, o.rel)
	}
	// A folder whose name changes only in case is emptied by now, and is made
	// in its new spelling. One that still holds a file keeps its name.
	renamed := map[string]bool{}
	for _, o := range ops {
		if d := respeltFolder(o.respelt, o.rel); d != "" && !renamed[d] {
			renamed[d] = true
			_ = removeEmptied(rt, filepath.FromSlash(d))
		}
	}
	for _, o := range ops {
		if o.to == nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return fail(err, "")
		}
		if beforeWrite != nil {
			beforeWrite(o.rel)
		}
		why, done := changedSince(rt, again.anew(), o.step, o.there, o.seen, o.hash, began)
		if why != "" {
			return refuse(o, why)
		}
		if done {
			continue
		}
		// A write puts a new file at its name, by rename, and never writes
		// through the file there, so the file's other names in the folder
		// keep it unchanged, as git checkout and rsync leave them. Only a
		// change of mode of a file with no other name is a chmod.
		name := filepath.FromSlash(o.rel)
		if o.chmod && o.staged == "" {
			why, err := chmodOnly(rt, name, o.to.Mode.Perm())
			if why != "" {
				return refuse(o, why)
			}
			if err != nil {
				return fail(err, o.rel)
			}
			out.Files = append(out.Files, o.rel)
			if placed != nil {
				placed(o.rel)
			}
			continue
		}
		var err error
		if d := filepath.Dir(name); d != "." {
			err = rt.MkdirAll(d, 0o755)
		}
		if err == nil {
			err = placeStaged(rt, o.staged, name)
		}
		if err != nil {
			return fail(err, o.rel)
		}
		out.Files = append(out.Files, o.rel)
		if placed != nil {
			placed(o.rel)
		}
	}
	sort.Strings(out.Files)
	return out, none, nil
}

// shownFile is one file of a dry run: the state the apply would leave it in
// (to; nil: removed), and the folder's file there now.
type shownFile struct {
	rel    string
	to     *workspace.File
	exists bool        // the folder holds something at rel
	mode   fs.FileMode // what it holds, when it was read
	unread bool        // it could not be read: a folder, or unreadable
	same   bool        // it holds to's bytes already: only the mode changes
}

// preview is a dry run's answer: each shown file's change against the
// folder now, with a unified diff when both sides are small text, within
// the 1 MiB of diffs a turn's turn.changed holds.
func (c *Connector) preview(ctx context.Context, rt *os.Root, shown []shownFile, conflicts []ConflictFile) (queue.PreviewResult, error) {
	p := queue.PreviewResult{Files: make([]queue.PreviewFile, 0, len(shown)), Count: len(shown)}
	for _, f := range conflicts {
		p.Conflicts = append(p.Conflicts, queue.ApplyConflict{Path: f.Path, Why: f.Why, Markers: f.Why == WhyMarkers})
	}
	small := func(f *workspace.File) bool {
		return f != nil && f.Mode&fs.ModeSymlink == 0 && f.Size <= workspace.MaxFileDiff
	}
	src := blobs.Local{Store: c.Store}
	if c.Remote != nil {
		src.From = c.Remote
		// Every file to show, fetched at once, as the apply fetches them.
		var hs []string
		for _, f := range shown {
			if small(f.to) {
				hs = append(hs, f.to.Hash)
			}
		}
		if err := src.Fetch(ctx, hs); err != nil {
			if err := ctx.Err(); err != nil {
				return queue.PreviewResult{}, err
			}
			return queue.PreviewResult{}, ErrChangeset
		}
	}
	budget := workspace.MaxFileDiffs
	for _, f := range shown {
		if err := ctx.Err(); err != nil {
			return queue.PreviewResult{}, err
		}
		pf := queue.PreviewFile{Path: f.rel, Change: "modified"}
		switch {
		case !f.exists:
			pf.Change = "added"
		case f.to == nil:
			pf.Change = "deleted"
		case !f.unread && f.mode.IsRegular() && f.to.Mode.IsRegular() && f.mode.Perm() != f.to.Mode.Perm():
			// The apply leaves the file's permission bits as to has them
			// (stageFile, stageOwn), so a change of them is shown.
			pf.OldMode, pf.NewMode = modeText(f.mode), modeText(f.to.Mode)
		}
		if f.same {
			// Only its mode changes: no diff, and none left out.
			p.Files = append(p.Files, pf)
			continue
		}
		// Each side: the folder now, and what the apply would leave.
		var old, cur []byte
		ok := !f.unread
		if ok && f.exists {
			old, ok = readRegularIn(rt, filepath.FromSlash(f.rel), workspace.MaxFileDiff)
		}
		if ok && f.to != nil {
			if !small(f.to) {
				ok = false
			} else if b, err := blobs.ReadAll(ctx, src, f.to.Hash, workspace.MaxFileDiff); err == nil {
				cur = b
			} else {
				ok = false
			}
		}
		if ok && (!isText(old) || !isText(cur)) {
			ok = false
		}
		switch {
		case !ok, budget == 0:
			pf.DiffLeftOut, p.DiffsCut = true, p.DiffsCut || ok
		case bytes.Equal(old, cur):
			// Only its mode changes.
		default:
			d, add, rem, err := workspace.UnifiedCount(ctx, f.rel, old, cur, pf.Change)
			if errors.Is(err, workspace.ErrNoGit) {
				pf.DiffLeftOut, p.DiffsWhy = true, workspace.DiffsNoGit
				break
			}
			if err != nil {
				if cerr := ctx.Err(); cerr != nil {
					return queue.PreviewResult{}, cerr
				}
				pf.DiffLeftOut = true
				break
			}
			if len(d) > budget {
				pf.DiffLeftOut, p.DiffsCut = true, true
				break
			}
			budget -= len(d)
			pf.Diff, pf.Added, pf.Removed = &d, add, rem
		}
		p.Files = append(p.Files, pf)
	}
	return p, nil
}

// modeText is a file's permission bits as the preview shows them: "0644".
func modeText(m fs.FileMode) string { return fmt.Sprintf("%04o", m.Perm()) }

// readRegularIn reads the regular file name of rt, at most max bytes.
func readRegularIn(rt *os.Root, name string, max int) ([]byte, bool) {
	fi, err := rt.Lstat(name)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > int64(max) {
		return nil, false
	}
	f, err := rt.Open(name)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(max)+1))
	if err != nil || len(b) > max {
		return nil, false
	}
	return b, true
}

// isText: valid UTF-8 with no NUL byte.
func isText(b []byte) bool {
	return bytes.IndexByte(b, 0) < 0 && utf8.Valid(b)
}

// changeset reads the changeset blob h.
func (c *Connector) changeset(ctx context.Context, h string) (*workspace.Changeset, error) {
	var src blobs.Source = c.Store
	if c.Remote != nil {
		src = blobs.Local{Store: c.Store, From: c.Remote}
	}
	b, err := blobs.ReadAll(ctx, src, h, MaxChangeset)
	if err != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, ErrChangeset
	}
	var cs workspace.Changeset
	if json.Unmarshal(b, &cs) != nil {
		return nil, ErrChangeset
	}
	return &cs, nil
}

// hasMergeMarkers reads blob h from the store as a stream and reports
// whether it holds an update's merge markers. A blob that cannot be read
// refuses the apply (ErrChangeset), so a marked file is never written for want
// of a read.
func (c *Connector) hasMergeMarkers(ctx context.Context, h string) (bool, error) {
	src := blobs.Local{Store: c.Store}
	if c.Remote != nil {
		src.From = c.Remote
	}
	rc, err := src.Open(ctx, h)
	if err != nil {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		return false, ErrChangeset
	}
	defer rc.Close()
	marked, err := workspace.HasMergeMarkers(rc)
	if err != nil {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		return false, ErrChangeset
	}
	return marked, nil
}

// stageOwn writes a copy of the folder's own file name as tmp of rt, with
// f's mode, for a change of mode only: the folder already holds f's bytes,
// so no blob is needed, and every extended attribute of it is carried. It
// answers why the file cannot be staged, with no tmp left: it no longer
// holds f's bytes (edited since the check), or an attribute could not be
// carried.
func stageOwn(rt *os.Root, name, tmp string, f workspace.File) (string, error) {
	in, err := rt.Open(name)
	if err != nil {
		return WhyChanged, nil
	}
	defer in.Close()
	if fi, err := in.Stat(); err != nil || !fi.Mode().IsRegular() {
		return WhyChanged, nil
	}
	out, err := rt.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	if stagedHook != nil {
		stagedHook(out.Name())
	}
	// Hashed as it is copied, so the check needs no read of tmp: the new
	// mode may allow none (0000).
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(out, h), in)
	carried := err == nil && copyAttrs(in, out)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	if hex.EncodeToString(h.Sum(nil)) != f.Hash {
		_ = rt.Remove(tmp)
		return WhyChanged, nil
	}
	if !carried {
		_ = rt.Remove(tmp)
		return WhyLinked, nil
	}
	if err := rt.Chmod(tmp, f.Mode.Perm()); err != nil {
		return "", err
	}
	return "", nil
}

// chmodOnly sets the mode of the file name of rt, which had no other name
// when the apply staged its files, through the file it opens: so the file
// checked is the file changed. One given another name since is refused
// (WhyChanged), never chmod'ed.
func chmodOnly(rt *os.Root, name string, perm fs.FileMode) (why string, err error) {
	f, err := rt.Open(name)
	if err != nil {
		return WhyChanged, nil
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || otherNames(fi) {
		return WhyChanged, nil
	}
	return "", f.Chmod(perm)
}

// stageFile writes the file f, from its blob, as tmp of rt.
func (c *Connector) stageFile(ctx context.Context, rt *os.Root, src blobs.Local, tmp string, f workspace.File) error {
	if f.Mode&fs.ModeSymlink != 0 {
		b, err := blobs.ReadAll(ctx, src, f.Hash, 64<<10)
		if err != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
			return ErrChangeset
		}
		target, ok := workspace.LinkTarget(b)
		if !ok {
			return ErrChangeset
		}
		return rt.Symlink(target, tmp)
	}
	if err := src.Fetch(ctx, []string{f.Hash}); err != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		return ErrChangeset
	}
	p := c.Store.Path(f.Hash)
	// A clone of the blob where the disk has them: no bytes copied.
	if !cloneInto(rt, tmp, p) {
		if err := copyInto(rt, tmp, p, f.Mode.Perm()); err != nil {
			return err
		}
	}
	if err := rt.Chmod(tmp, f.Mode.Perm()); err != nil { // the umask narrowed it
		return err
	}
	got, _, ok, err := hashIn(rt, tmp)
	if err != nil || !ok || got != f.Hash {
		return ErrChangeset
	}
	return nil
}

// stagedHook, when set (by a test only), runs as stageOwn makes its new
// file, with its path: an attribute the folder gives it then.
var stagedHook func(tmp string)

// lookAgain, when set (by a test only), runs as the look again reaches each
// file, before it is looked at: a write in the folder, or a stop, then.
var lookAgain func(rel string)

// beforeWrite, when set (by a test only), runs just before each file's own
// look and its write or removal: a write in the folder then.
var beforeWrite func(rel string)

// placed, when set (by a test only), runs after each file is put in place:
// a stop then.
var placed func(rel string)

// changedSince says why the file of st, about to be written or removed, is no
// longer as the conflict check found it (there; seen, and hash when it read
// it) nor as st leaves it, or "" when it is one of the two; done says it is
// already as st leaves it. look is the lookup of the look again, or one
// taken anew from it (lookup.anew); began is when the check began (Unix
// nanoseconds). A file that workspace.Keeps says is still the one seen is
// unchanged; any other is read again, so one touched and not changed is
// still as it was. (From #107, by Kunal Roy Choudhury.)
func changedSince(rt *os.Root, look *lookup, st workspace.Step, there bool, seen fs.FileInfo, hash string, began int64) (why string, done bool) {
	now, _, why := look.at(st)
	if why != "" {
		return why, false
	}
	gone := WhyRemoved
	if !there || st.To == nil {
		gone = ""
	}
	if !now {
		return gone, st.To == nil
	}
	name := filepath.FromSlash(st.Path)
	if there && seen != nil {
		was := workspace.File{Size: seen.Size(), Mode: seen.Mode(), ModTime: seen.ModTime().UnixNano()}
		if fi, err := rt.Lstat(name); err == nil && workspace.Keeps(was, fi, began) {
			return "", false
		}
	}
	cur, mode, exists, err := hashIn(rt, name)
	switch {
	case err != nil:
		return WhyNotFile, false
	case !exists:
		return gone, st.To == nil
	case st.To != nil && cur == st.To.Hash && mode&fs.ModeSymlink == st.To.Mode&fs.ModeSymlink && (!mode.IsRegular() || mode == st.To.Mode):
		return "", true
	case there && seen != nil && hash != "" && cur == hash && mode == seen.Mode():
		return "", false
	case !there:
		return WhyAdded, false
	}
	return WhyChanged, false
}

// placeStaged puts the staged file at name, by rename, so a reader never
// sees half a file. A folder in the way that holds no file goes first,
// with the empty folders in it: the changes emptied it (a folder becomes a
// file). One that holds a file, such as one made since the check, stops it.
func placeStaged(rt *os.Root, staged, name string) error {
	if fi, err := rt.Lstat(name); err == nil && fi.IsDir() {
		if err := removeEmptied(rt, name); err != nil {
			return err
		}
	}
	return rt.Rename(staged, name)
}

// removeAllIn removes the folder name of rt and all it holds.
func removeAllIn(rt *os.Root, name string) {
	_ = rt.RemoveAll(name)
}

// copyInto writes a new file tmp of rt with src's bytes.
func copyInto(rt *os.Root, tmp, src string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := rt.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// asBase says whether the file name of rt is, without reading it, the file f
// that a Base which began reading the folder at taken recorded: the one rule
// a checkpoint keeps a hash by (workspace.Keeps). Size, time and mode alone
// are no proof: a file moved over another keeps its own time, and touch -r,
// cp -p and rsync -t set any time; its change time, which no one can set
// back, must be older than taken too. A taken of 0 (a changeset made before
// 0.6.7) proves nothing.
func asBase(rt *os.Root, name string, f workspace.File, taken int64) bool {
	fi, err := rt.Lstat(name)
	return err == nil && taken != 0 && workspace.Keeps(f, fi, taken)
}

// hashIn hashes the file name of rt as workspace.Walk does. A missing file
// is not an error: exists is false.
func hashIn(rt *os.Root, name string) (hash string, mode fs.FileMode, exists bool, err error) {
	fi, err := rt.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return "", 0, false, nil
	}
	if err != nil {
		return "", 0, false, err
	}
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		target, err := rt.Readlink(name)
		if err != nil {
			return "", 0, false, err
		}
		sum := sha256.Sum256(workspace.LinkContent(target))
		return hex.EncodeToString(sum[:]), fi.Mode(), true, nil
	case fi.Mode().IsRegular():
		f, err := rt.Open(name)
		if err != nil {
			return "", 0, false, err
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return "", 0, false, err
		}
		return hex.EncodeToString(h.Sum(nil)), fi.Mode(), true, nil
	}
	return "", 0, false, errors.New("not a file")
}

// Jobs is the connector as the machine's runner calls it (runner.FolderSide):
// the answers in the queue's words.
type Jobs struct {
	*Connector
	// Home is the person's home folder on this machine: the ~ of a folder
	// a person typed. Empty is the process's own (os.UserHomeDir).
	Home string
}

// home is j.Home, or the process's own home folder when that is empty.
func (j Jobs) home() string {
	if j.Home != "" {
		return j.Home
	}
	h, _ := os.UserHomeDir()
	return h
}

// FolderJob is Folders.Add, for a folder job: a folder a person typed,
// checked and registered. A leading ~ is this machine's home (folders.Expand),
// and the folder is registered by its expanded path. Its errors are one
// sentence each, naming no path. A job stopped while the folder was checked
// registers nothing.
func (j Jobs) FolderJob(ctx context.Context, path string) (string, error) {
	path, err := folders.Expand(path, j.home())
	if err != nil {
		return "", err
	}
	if err := folders.Check(path); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", errors.New("the folder job was stopped")
	}
	return j.Folders.Register(path)
}

// ListJob is folders.List, for a folder list job: the folders inside the
// folder at path, on this machine, with this machine's home. It reads names
// only and registers nothing.
func (j Jobs) ListJob(ctx context.Context, path string) (queue.FolderListing, error) {
	home := j.home()
	l, err := folders.List(path, home, queue.MaxListed, queue.MaxListedBytes)
	if err != nil {
		return queue.FolderListing{}, err
	}
	if err := ctx.Err(); err != nil {
		return queue.FolderListing{}, errors.New("the folder job was stopped")
	}
	return queue.FolderListing{Path: l.Path, Parent: l.Parent, Home: home, Folders: l.Folders, More: l.More}, nil
}

// MakeJob is folders.Make, for a folder make job: a new folder, name, inside
// the folder at parent on this machine. It registers nothing. A job stopped
// before it ran makes nothing.
func (j Jobs) MakeJob(ctx context.Context, parent, name string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", errors.New("the folder job was stopped")
	}
	return folders.Make(parent, name, j.home())
}

// PreviewJob is PreviewPlaces, for a preview job: Apply's dry run.
func (j Jobs) PreviewJob(ctx context.Context, places []workspace.Place, from, to string, checkMarkers bool, left ...queue.LeftFile) (queue.PreviewResult, error) {
	return j.PreviewPlaces(ctx, places, from, to, checkMarkers, left...)
}

// ApplyJob is Apply, for an apply job (runner.FolderSide): the files
// written; or the conflicts that refused it; or, partial, the files written
// before it stopped with Wrote some; or err, nothing written. A refusal or a
// failure says why in Reason, and the path it stopped at, when one did.
func (j Jobs) ApplyJob(ctx context.Context, places []workspace.Place, from, to string, checkMarkers bool, left ...queue.LeftFile) (queue.ApplyResult, error) {
	done, err := j.ApplyPlaces(ctx, places, from, to, checkMarkers, left...)
	var cf *Conflict
	var we *WriteError
	switch {
	case err == nil:
		return queue.ApplyResult{Files: done.Files}, nil
	case errors.As(err, &cf):
		out := make([]queue.ApplyConflict, len(cf.Files))
		for i, x := range cf.Files {
			out[i] = queue.ApplyConflict{Path: x.Path, Why: x.Why, Markers: x.Why == WhyMarkers || x.Why == WhyLeft}
		}
		return queue.ApplyResult{Files: []string{}, Conflicts: out, Reason: queue.ApplyConflicted, Wrote: queue.WroteNone}, nil
	case errors.Is(err, ErrPartial):
		return queue.ApplyResult{Files: done.Files, Reason: done.Reason, Wrote: queue.WroteSome, StoppedAt: done.StoppedAt}, nil
	}
	res := queue.ApplyResult{Files: []string{}, Reason: reasonOf("", err), Wrote: queue.WroteNone}
	if errors.As(err, &we) {
		res.StoppedAt = we.Path
	}
	return res, err
}
