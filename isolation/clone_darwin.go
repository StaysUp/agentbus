package isolation

import (
	"context"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

// cloneTree copies the folder src to dst, which must not exist, in one
// clonefile(2) call where the disk is APFS: the copy shares every block
// with src until either side writes it; that one call is quick, and a stop
// waits for it. Anywhere else, file by file, until ctx ends.
func cloneTree(ctx context.Context, src, dst string) (string, []string, error) {
	if err := unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW); err == nil {
		return MethodClone, nil, nil
	}
	return copyTree(ctx, src, dst)
}

// cloneFile copies the file src to dst, which must not exist, by
// clonefile(2), or byte by byte where the disk cannot clone.
func cloneFile(src, dst string, perm fs.FileMode) error {
	if unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW) == nil {
		return nil
	}
	_, err := copyFile(context.Background(), src, dst, perm, false)
	return err
}

// cloneFrom copies the open file in to dst, which must not exist: a
// clonefile(2) of the very file in is, where the disk can, else byte by byte.
// It never looks in's name up again, so a name a turn swaps for a link
// cannot change what is copied.
func cloneFrom(ctx context.Context, in *os.File, dst string, perm fs.FileMode) error {
	if unix.Fclonefileat(int(in.Fd()), unix.AT_FDCWD, dst, 0) == nil {
		return nil
	}
	_, err := copyFrom(ctx, in, dst, perm, false)
	return err
}

// cloneAt copies the file src, the runner's own, to the new entry name of
// d by clonefileat(2), or byte by byte where the disk cannot clone: name is
// looked up in d only, and a link put there is never followed.
func cloneAt(src string, d *os.Root, name string, perm fs.FileMode) error {
	df, err := d.Open(".")
	if err != nil {
		return err
	}
	defer df.Close()
	if unix.Clonefileat(unix.AT_FDCWD, src, int(df.Fd()), name, unix.CLONE_NOFOLLOW) == nil {
		return nil
	}
	return copyAt(src, d, name, perm, false)
}
