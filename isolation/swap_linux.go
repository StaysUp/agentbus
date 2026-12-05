package isolation

import (
	"os"

	"golang.org/x/sys/unix"
)

// renameSwap makes name a of folder ad and name b of folder bd trade
// places, in one step (renameat2, RENAME_EXCHANGE, Linux 3.15: ext4, xfs,
// btrfs, tmpfs and overlayfs have it; NFS has not).
func renameSwap(ad *os.File, a string, bd *os.File, b string) error {
	return unix.Renameat2(int(ad.Fd()), a, int(bd.Fd()), b, unix.RENAME_EXCHANGE)
}

// renamePlace gives the file named from in folder fd the name to in folder
// td, only when nothing has it (renameat2, RENAME_NOREPLACE): os.ErrExist
// otherwise.
func renamePlace(fd *os.File, from string, td *os.File, to string) error {
	return unix.Renameat2(int(fd.Fd()), from, int(td.Fd()), to, unix.RENAME_NOREPLACE)
}

// diskOf is the id of the disk that holds path.
func diskOf(path string) (uint64, error) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return 0, err
	}
	return uint64(st.Dev), nil
}
