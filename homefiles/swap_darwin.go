package homefiles

import "golang.org/x/sys/unix"

// swapNames makes the names a in the folder da and b in db change places, in
// one step. A disk that cannot is an error.
func swapNames(da int, a string, db int, b string) error {
	return unix.RenameatxNp(da, a, db, b, unix.RENAME_SWAP)
}
