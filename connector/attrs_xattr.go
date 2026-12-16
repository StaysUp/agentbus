//go:build darwin || linux

package connector

import (
	"bytes"
	"errors"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// copyAttrs gives out every extended attribute of in, with its value, and
// takes from out each one in lacks: out is new, and may have been given
// some by its folder, such as a Linux access ACL from the folder's default
// one, which would grant access the file in never gave. On macOS they
// include com.apple.provenance and a resource fork; on Linux, an ACL. False
// when one could not be read, set or taken away, and out does not already
// hold it as in does; a disk without attributes has none to carry.
func copyAttrs(in, out *os.File) bool {
	src, dst := int(in.Fd()), int(out.Fd())
	names, ok := attrNames(src)
	if !ok {
		return false
	}
	have, ok := attrNames(dst)
	if !ok {
		return false
	}
	carried := map[string]bool{}
	for _, name := range names {
		carried[name] = true
	}
	for _, name := range have {
		// macOS answers a removal of com.apple.provenance with success and
		// keeps it; it grants no access, so only an error refuses.
		if !carried[name] && unix.Fremovexattr(dst, name) != nil {
			return false
		}
	}
	for _, name := range names {
		v, ok := attr(src, name)
		if !ok {
			return false
		}
		if unix.Fsetxattr(dst, name, v, 0) == nil {
			continue
		}
		if have, ok := attr(dst, name); !ok || !bytes.Equal(have, v) {
			return false
		}
	}
	return true
}

// attrNames lists the extended attributes of the open file fd: none on a
// disk without them.
func attrNames(fd int) ([]string, bool) {
	n, err := unix.Flistxattr(fd, nil)
	if errors.Is(err, unix.ENOTSUP) {
		return nil, true
	}
	if err != nil {
		return nil, false
	}
	if n == 0 {
		return nil, true
	}
	list := make([]byte, n)
	if n, err = unix.Flistxattr(fd, list); err != nil {
		return nil, false
	}
	return strings.Split(strings.TrimRight(string(list[:n]), "\x00"), "\x00"), true
}

// attr reads the extended attribute name of the open file fd.
func attr(fd int, name string) ([]byte, bool) {
	n, err := unix.Fgetxattr(fd, name, nil)
	if err != nil {
		return nil, false
	}
	v := make([]byte, n)
	if n > 0 {
		if n, err = unix.Fgetxattr(fd, name, v); err != nil {
			return nil, false
		}
	}
	return v[:n], true
}
