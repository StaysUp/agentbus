package runner

import (
	"encoding/binary"
	"io/fs"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/unix"
)

// fileBytes is the bytes the file at path, fi, takes on disk that no other
// file shares: on APFS, a copy made by clonefile(2) shares every block with
// the folder it was cloned from until one is written, and removing it frees
// none of them (measured 2026-12-21: a copy's ignored build/, 1,043,890,176
// bytes by its blocks, held 0 of its own). It is getattrlist's
// ATTR_CMNEXT_PRIVATESIZE (macOS 10.15 and later); a file it cannot be read
// for counts by its blocks, and the runner logs that once (privateUnread). Blocks two clones share with each other, and with
// nothing else, count in neither, so the sum is what removing one file at a
// time would free, a floor of what removing all of them would.
func fileBytes(path string, fi fs.FileInfo) int64 {
	if !fi.Mode().IsRegular() {
		return blocksOf(fi)
	}
	if n, ok := privateSize(path); ok {
		return n
	}
	privateUnread.Store(true)
	return blocksOf(fi)
}

// attrCmnExtPrivateSize is ATTR_CMNEXT_PRIVATESIZE, asked in the fork
// attributes' place with FSOPT_ATTR_CMN_EXTENDED (sys/attr.h).
const attrCmnExtPrivateSize = 0x00000008

func privateSize(path string) (int64, bool) {
	p, err := unix.BytePtrFromString(path)
	if err != nil {
		return 0, false
	}
	al := unix.Attrlist{Bitmapcount: unix.ATTR_BIT_MAP_COUNT, Forkattr: attrCmnExtPrivateSize}
	// The reply, packed at 4 bytes: its length (uint32), then the off_t
	// asked.
	var buf [16]byte
	_, _, errno := unix.Syscall6(unix.SYS_GETATTRLIST, uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&al)),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unix.FSOPT_NOFOLLOW|unix.FSOPT_ATTR_CMN_EXTENDED), 0)
	if errno != 0 || binary.NativeEndian.Uint32(buf[:4]) < 12 {
		return 0, false
	}
	return int64(binary.NativeEndian.Uint64(buf[4:12])), true
}

// privateUnread is set once a file's own bytes could not be read and it
// counted by its blocks: the storage step logs it once (privateOnce).
var privateUnread atomic.Bool
