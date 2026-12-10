package isolation

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// cowFile says why src cannot be reflinked to dst, or "".
func cowFile(src, dst string) string {
	in, err := os.Open(src)
	if err != nil {
		return "the folder for copies cannot be read"
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "the folder for copies cannot be written"
	}
	defer out.Close()
	if !reflink(out, in) {
		var st unix.Statfs_t
		_ = unix.Statfs(src, &st)
		return fmt.Sprintf("the disk of this runner's copies (filesystem type 0x%x) cannot reflink", st.Type)
	}
	return ""
}
