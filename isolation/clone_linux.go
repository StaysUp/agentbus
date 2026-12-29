package isolation

import (
	"context"
	"io/fs"
	"os"
)

// cloneTree copies the folder src to dst file by file, each one a reflink
// (FICLONE) where the disk has them, such as btrfs and xfs, and a plain copy
// where it does not, such as ext4.
func cloneTree(ctx context.Context, src, dst string) (string, []string, error) {
	return copyTree(ctx, src, dst)
}

// cloneFile copies the file src to dst, which must not exist, as a reflink
// where the disk has them.
func cloneFile(src, dst string, perm fs.FileMode) error {
	_, err := copyFile(context.Background(), src, dst, perm, true)
	return err
}

// cloneFrom copies the open file in to dst, which must not exist, as a
// reflink where the disk has them. It never looks in's name up again.
func cloneFrom(ctx context.Context, in *os.File, dst string, perm fs.FileMode) error {
	_, err := copyFrom(ctx, in, dst, perm, true)
	return err
}

// cloneAt copies the file src, the runner's own, to the new entry name of
// d, as a reflink where the disk has them: name is looked up in d only.
func cloneAt(src string, d *os.Root, name string, perm fs.FileMode) error {
	return copyAt(src, d, name, perm, true)
}
