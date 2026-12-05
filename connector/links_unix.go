//go:build unix

package connector

import (
	"io/fs"
	"syscall"
)

// otherNames says the file fi has more than one name: a hard link to it is
// somewhere, in the folder or out of it.
func otherNames(fi fs.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && uint64(st.Nlink) > 1
}
