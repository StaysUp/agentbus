//go:build linux || darwin

package workspace

import "golang.org/x/sys/unix"

// Snapshot readers open Entry.Path directly. A rooted lookup can succeed
// with a shorter name, but keep the listing error if the reader cannot open it.
func listPathTooLong(path string) bool { return len(path) >= unix.PathMax }
