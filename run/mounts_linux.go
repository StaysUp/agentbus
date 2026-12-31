package run

import (
	"os"
	"slices"
	"strconv"
	"strings"
)

// nearTypes are the file systems the kernel serves from this machine's own
// disks or memory. Any other (nfs, cifs, fuse, 9p, autofs) may never answer.
var nearTypes = []string{"ext2", "ext3", "ext4", "xfs", "btrfs", "zfs", "bcachefs", "f2fs", "jfs", "tmpfs", "ramfs", "rootfs", "devtmpfs",
	"overlay", "squashfs", "erofs", "iso9660", "udf", "vfat", "exfat", "ntfs3", "hfsplus"}

// farMounts are the places another machine's or a program's file system is
// mounted at, or would be on first use (autofs), from the kernel's own list.
func farMounts() ([]string, error) {
	b, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	return farMountsOf(string(b)), nil
}

// farMountsOf reads mountinfo (proc_pid_mountinfo(5)): the mount point is the
// fifth field, and the type the first after " - ".
func farMountsOf(info string) []string {
	var out []string
	for line := range strings.Lines(info) {
		before, after, ok := strings.Cut(line, " - ")
		f, t := strings.Fields(before), strings.Fields(after)
		if ok && len(f) > 4 && len(t) > 0 && !slices.Contains(nearTypes, t[0]) {
			out = append(out, unescapeMount(f[4]))
		}
	}
	return out
}

// unescapeMount undoes the kernel's \040 for a space, and its like.
func unescapeMount(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
