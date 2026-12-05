package isolation

import (
	"os"

	"golang.org/x/sys/unix"
)

// renameSwap makes name a of folder ad and name b of folder bd trade
// places, in one step (renameatx_np, RENAME_SWAP; APFS and HFS+ have it).
func renameSwap(ad *os.File, a string, bd *os.File, b string) error {
	return unix.RenameatxNp(int(ad.Fd()), a, int(bd.Fd()), b, unix.RENAME_SWAP)
}

// renamePlace gives the file named from in folder fd the name to in folder
// td, only when nothing has it (renameatx_np, RENAME_EXCL): os.ErrExist
// otherwise.
func renamePlace(fd *os.File, from string, td *os.File, to string) error {
	return unix.RenameatxNp(int(fd.Fd()), from, int(td.Fd()), to, unix.RENAME_EXCL)
}

// diskOf is the id of the disk that holds path.
func diskOf(path string) (uint64, error) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return 0, err
	}
	return uint64(st.Dev), nil
}
