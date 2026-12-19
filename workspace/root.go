package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// A folder a turn can write (a copy, or the layer a copy's writes land in) is
// read only through an os.Root opened on it: every name is looked up inside
// that folder, so no link a turn makes, and no folder it swaps for a link
// while it is read, can lead a read outside it. A link inside is recorded as
// a link and never followed: what is opened must be the very file a listing
// or an Lstat found under that name (OpenIn).

// ErrChanged: the name no longer names the file that was found there (a
// turn replaced it while it was read). A caller may take it as gone.
var ErrChanged = errors.New("workspace: a file changed while it was read")

// OpenIn opens the regular file rel of rt for reading, when it is still the
// file info (an Lstat of rel) describes: never a link at rel, never a file
// that took its place, and never a wait (a named pipe is refused).
func OpenIn(rt *os.Root, rel string, info fs.FileInfo) (*os.File, error) {
	if !info.Mode().IsRegular() {
		return nil, ErrChanged
	}
	f, err := rt.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || !os.SameFile(fi, info) {
		f.Close()
		return nil, ErrChanged
	}
	return f, nil
}

// ReadlinkIn is the target of the link rel of rt.
func ReadlinkIn(rt *os.Root, rel string) (string, error) {
	return rt.Readlink(rel)
}

// HashIn hashes the file rel of rt, whose Lstat is info, as Walk does: a
// file's content, a link's target. It stops with ctx's error when ctx ends.
func HashIn(ctx context.Context, rt *os.Root, rel string, info fs.FileInfo) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		target, err := rt.Readlink(rel)
		if err != nil {
			return "", err
		}
		return hashBytes(LinkContent(target)), nil
	}
	f, err := OpenIn(rt, rel, info)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return hashReader(ctx, f)
}

// HashFileIn hashes the file rel of rt as HashOf does, without following a
// link: a missing file is fs.ErrNotExist; a folder or a device is an error.
func HashFileIn(rt *os.Root, rel string) (string, fs.FileMode, error) {
	info, err := rt.Lstat(rel)
	if err != nil {
		return "", 0, err
	}
	if info.Mode()&fs.ModeSymlink == 0 && !info.Mode().IsRegular() {
		return "", info.Mode(), errors.New("not a file")
	}
	h, err := HashIn(context.Background(), rt, rel, info)
	return h, info.Mode(), err
}

// dirIn opens the folder rel of rt as a root of its own, when it is still
// the folder info describes ("" is rt's own top, info nil): each name in it
// is then looked up in that very folder, whatever its path names by then.
// A folder that is gone, or is no longer that folder, is fs.ErrNotExist.
func dirIn(rt *os.Root, rel string, info fs.FileInfo) (*os.Root, error) {
	name := rel
	if name == "" {
		name = "."
	}
	sub, err := rt.OpenRoot(name)
	if err != nil {
		if errors.Is(err, syscall.ENOTDIR) {
			return nil, fs.ErrNotExist
		}
		return nil, err
	}
	fi, err := sub.Stat(".")
	if err != nil {
		sub.Close()
		return nil, err
	}
	if !fi.IsDir() || (info != nil && !os.SameFile(fi, info)) {
		sub.Close()
		return nil, fs.ErrNotExist
	}
	return sub, nil
}

// names are the names the folder dir holds.
func names(dir *os.Root) ([]string, error) {
	d, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer d.Close()
	return d.Readdirnames(-1)
}
