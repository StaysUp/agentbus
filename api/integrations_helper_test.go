package api

import (
	"os"
	"testing"

	"github.com/staysup/agentbus/gitmirror"
)

// testMirrors are git mirrors on an os.Root of a temp folder, as the
// command opens control's.
func testMirrors(t *testing.T) *gitmirror.Mirrors {
	t.Helper()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	m, err := gitmirror.New(root)
	if err != nil {
		t.Fatal(err)
	}
	return m
}
