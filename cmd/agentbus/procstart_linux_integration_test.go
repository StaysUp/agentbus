//go:build integration && linux

package main

import (
	"os"
	"strconv"
	"testing"
)

// procStart is the arguments and environment process pid started with, as
// any process of the same user reads them (/proc/<pid>/cmdline, environ).
func procStart(t *testing.T, pid int) []byte {
	t.Helper()
	var out []byte
	for _, f := range []string{"cmdline", "environ"} {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/" + f)
		if err != nil {
			t.Fatalf("%s of %d: %v", f, pid, err)
		}
		out = append(out, b...)
	}
	return out
}
