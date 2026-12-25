package main

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// testDiskFree reads AGENTBUS_TEST_DISK_FREE's value v: a number of bytes,
// which holds for the runner's life, or the absolute path of a file that
// holds one, read at every reading. ok is false for anything else. Tests
// only.
func testDiskFree(v string) (free func() (int64, error), ok bool) {
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		if n < 0 {
			return nil, false
		}
		return func() (int64, error) { return n, nil }, true
	}
	if !filepath.IsAbs(v) {
		return nil, false
	}
	return func() (int64, error) {
		b, err := os.ReadFile(v)
		if err != nil {
			return 0, errors.New("the test's free space could not be read")
		}
		n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		if err != nil || n < 0 {
			return 0, errors.New("the test's free space is not a number of bytes")
		}
		return n, nil
	}, true
}
