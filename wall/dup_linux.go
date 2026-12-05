package wall

import "syscall"

// dup makes descriptor to the same open file as from (dup3(2): Linux has no
// dup2 on every architecture).
func dup(from, to int) error { return syscall.Dup3(from, to, 0) }
