package run

import (
	"syscall"
	"unsafe"
)

// From sys/mount.h.
const (
	mntNoWait = 2      // answer from what the kernel holds, asking no file system
	mntLocal  = 0x1000 // the file system is on this machine
)

// farMounts are the places another machine's or a program's file system is
// mounted at, or would be on first use (autofs).
func farMounts() ([]string, error) {
	n, err := syscall.Getfsstat(nil, mntNoWait)
	if err != nil {
		return nil, err
	}
	buf := make([]syscall.Statfs_t, n+8)
	if n, err = syscall.Getfsstat(buf, mntNoWait); err != nil {
		return nil, err
	}
	var out []string
	for i := range buf[:n] {
		if buf[i].Flags&mntLocal == 0 || cString(buf[i].Fstypename[:]) == "autofs" {
			out = append(out, cString(buf[i].Mntonname[:]))
		}
	}
	return out, nil
}

func cString(b []int8) string {
	for i, c := range b {
		if c == 0 {
			return string(unsafe.Slice((*byte)(unsafe.Pointer(&b[0])), i))
		}
	}
	return ""
}
