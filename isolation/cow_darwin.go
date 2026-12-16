package isolation

import "golang.org/x/sys/unix"

// cowFile says why src cannot be cloned to dst, or "".
func cowFile(src, dst string) string {
	if unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW) != nil {
		return "the disk of this runner's copies cannot clone (it is not APFS)"
	}
	return ""
}
