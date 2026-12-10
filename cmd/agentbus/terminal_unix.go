//go:build darwin || linux

package main

import (
	"io"
	"os"

	"golang.org/x/sys/unix"
)

// terminal says w is a terminal a person reads, not a pipe, a file or a
// service manager's log.
func terminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	_, err := unix.IoctlGetTermios(int(f.Fd()), termiosGet)
	return err == nil
}
