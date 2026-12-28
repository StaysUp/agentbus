//go:build !darwin && !linux

package isolation

import (
	"context"
	"io/fs"
	"os"
)

// cloneTree copies the folder src to dst file by file.
func cloneTree(ctx context.Context, src, dst string) (string, []string, error) {
	return copyTree(ctx, src, dst)
}

// cloneFile copies the file src to dst, which must not exist.
func cloneFile(src, dst string, perm fs.FileMode) error {
	_, err := copyFile(context.Background(), src, dst, perm, false)
	return err
}

// cloneFrom copies the open file in to dst, which must not exist.
func cloneFrom(ctx context.Context, in *os.File, dst string, perm fs.FileMode) error {
	_, err := copyFrom(ctx, in, dst, perm, false)
	return err
}

// cloneAt copies the file src, the runner's own, to the new entry name of
// d: name is looked up in d only.
func cloneAt(src string, d *os.Root, name string, perm fs.FileMode) error {
	return copyAt(src, d, name, perm, false)
}
