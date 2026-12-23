package run

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// testTurnTempRoot is a test's own root of turns' temp folders, in its own
// t.TempDir: a test never writes the machine's real root (TurnTempRoot),
// where a runner's turns are (review P3, 2026-12-21). It goes with the
// test's temp folder.
func testTurnTempRoot(t testing.TB) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "ab")
}

// shortTestRoot is a test's own root of turns' temp folders as short as the
// machine's real one (TurnTempRoot), beside it: a new folder of the same
// length whose name starts with t, so it is never a runner's. For a test
// that binds a socket in a turn's TMPDIR, where t.TempDir is too long. It
// is removed with what is left in it when the test ends.
func shortTestRoot(t testing.TB) string {
	t.Helper()
	real := TurnTempRoot(os.Getenv)
	parent, n := filepath.Dir(real), len(filepath.Base(real))
	for {
		dir := filepath.Join(parent, ("t" + randomHex(n))[:n])
		err := os.Mkdir(dir, 0o700)
		if err == nil {
			t.Cleanup(func() { _ = removeTree(dir) })
			return dir
		}
		if !errors.Is(err, fs.ErrExist) {
			t.Fatal(err)
		}
	}
}
