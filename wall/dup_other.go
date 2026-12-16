//go:build !linux

package wall

import "syscall"

// dup makes descriptor to the same open file as from (dup2(2)).
func dup(from, to int) error { return syscall.Dup2(from, to) }
