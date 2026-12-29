package isolation

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"github.com/staysup/agentbus/workspace"
)

// Clearing what rebuilds itself, for a runner that makes room on its disk
// (runner/disk.go). A space's cache and temps are its tools' build and
// package caches and its turns' private temp folders: the next turn there
// makes them again (CacheDir, TempDir). They are cleared whole and nothing
// else is: never the copy, its record or its checkpoints, so a space's
// unapplied work stays. The caller holds the space's job lock, so no job of
// the space runs while they go.

// ErrNotRebuildable: the part named is not a space's cache or temps, or the
// space has no record, so this package does not clear it.
var ErrNotRebuildable = errors.New("isolation: only a recorded space's cache and temps are cleared")

// ClearRebuildable removes p, a space's cache or temps as Parts lists them,
// with what it holds. The path is worked out again from p's workdir, kind
// and id, never taken from p.Path, so nothing else can be named. A part
// already gone is no error.
func ClearRebuildable(workdir string, p Part) error {
	if !p.Recorded || !spaceName.MatchString(p.space) {
		return ErrNotRebuildable
	}
	var dir string
	switch p.Kind {
	case PartCache:
		dir = filepath.Join(workdir, cachesFolder, p.space)
	case PartTemp:
		dir = filepath.Join(workdir, tempsFolder, p.space)
	default:
		return ErrNotRebuildable
	}
	if fi, err := os.Lstat(RecordPath(workdir, p.space)); err != nil || !fi.Mode().IsRegular() {
		return ErrNotRebuildable
	}
	fi, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		// A link or file in its place is no folder this package made: it is
		// left as it is, and nothing is followed through it.
		return ErrNotRebuildable
	}
	return removeAll(dir)
}

// Temps outside the workdir. A runner may keep its turns' temp folders under
// a root of its own outside its folder, one folder per copy, named by the
// copy's key: <root>/<key> (a short private root, so a socket path fits).
// Such a folder is the copy's temps as .temps/<space> is, and goes when they
// go. Nothing else under the root is listed or removed: only a real folder,
// owned by the runner's user, named by the key of a copy that has a record
// in the workdir, under a root that is a real folder of that user. A file, a
// link, another user's folder or a name no copy is keyed by is not the
// runner's to prove, and stays.

// OutsideTemps lists the copies' temp folders under root, one Part of kind
// temp each, with Recorded set: only what ClearOutsideTemp would clear.
func OutsideTemps(root, workdir string) []Part {
	if !ownDir(root) {
		return nil
	}
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	keys := map[workspace.CopyKey]string{}
	for id, k := range keysOf(workdir) {
		keys[k] = id
	}
	var out []Part
	for _, e := range ents {
		k, ok := workspace.ParseKey(e.Name())
		if !ok {
			continue
		}
		space, recorded := keys[k]
		if recorded && outsideTemp(root, k) == nil {
			out = append(out, Part{Path: filepath.Join(root, e.Name()), Key: k, space: space, Kind: PartTemp, Recorded: true})
		}
	}
	return out
}

// ClearOutsideTemp removes <root>/<key>, the temps of the copy key under a
// root outside the workdir, with what it holds, when the rules above hold.
// A folder already gone is no error; any other refusal is
// ErrNotRebuildable.
func ClearOutsideTemp(root, workdir string, key workspace.CopyKey) error {
	if !ownDir(root) || !HasKey(workdir, key) {
		return ErrNotRebuildable
	}
	if err := outsideTemp(root, key); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return removeAll(filepath.Join(root, key.String()))
}

// ClearKeyTemps removes <root>/<key> under each of roots: a copy's temps
// outside the workdir, as the job that closes the copy removes the copy
// (Close, and a close of a copy with no record). Only a real folder of the
// runner's user, in a root of its own, goes; a name not there is no error,
// and anything else at the name is refused.
func ClearKeyTemps(roots []string, key workspace.CopyKey) error {
	if key.IsZero() {
		return nil
	}
	for _, root := range roots {
		if !ownDir(root) {
			continue
		}
		err := outsideTemp(root, key)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := removeAll(filepath.Join(root, key.String())); err != nil {
			return err
		}
	}
	return nil
}

// outsideTemp is nil when <root>/<key> is a real folder of the runner's
// user. A name not there answers os.ErrNotExist.
func outsideTemp(root string, key workspace.CopyKey) error {
	if !key.Named() {
		return ErrNotRebuildable
	}
	fi, err := os.Lstat(filepath.Join(root, key.String()))
	if errors.Is(err, os.ErrNotExist) {
		return os.ErrNotExist
	}
	if err != nil || !fi.IsDir() || !ownedByMe(fi) {
		return ErrNotRebuildable
	}
	return nil
}

// ownDir says root is a real folder, not a link, of the runner's user.
func ownDir(root string) bool {
	if root == "" || !filepath.IsAbs(root) {
		return false
	}
	fi, err := os.Lstat(root)
	return err == nil && fi.IsDir() && ownedByMe(fi)
}

// ownedByMe says fi belongs to the process's user.
func ownedByMe(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}
