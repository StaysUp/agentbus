//go:build integration && darwin

package main

import (
	"testing"

	"golang.org/x/sys/unix"
)

// procStart is the arguments and environment process pid started with, as
// any process of the same user reads them (kern.procargs2).
func procStart(t *testing.T, pid int) []byte {
	t.Helper()
	b, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		t.Fatalf("kern.procargs2 of %d: %v", pid, err)
	}
	return b
}
