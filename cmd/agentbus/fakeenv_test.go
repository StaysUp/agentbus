package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A turn drops every AGENTBUS_ variable it inherits, so the fake agent's
// settings are named ABTEST_FAKE_*. A test that hands the fake an AGENTBUS_
// one leaves it none, and the turn waits instead of failing (12-07, 33
// minutes). This fails at once on any test file of the module, tracked or
// not, that names the old prefix in a string.
func TestNoTestHandsTheFakeAnAgentBusVariable(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	bad := `"AGENTBUS_` + `FAKE`
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// Go's own tools skip _ and . folders (_references holds other
		// projects' code).
		if d.IsDir() && p != root && (strings.HasPrefix(d.Name(), "_") || strings.HasPrefix(d.Name(), ".") || d.Name() == "testdata") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(b), "\n") {
			if strings.Contains(line, bad) {
				rel, _ := filepath.Rel(root, p)
				t.Errorf("%s:%d hands the fake agent an AGENTBUS_ variable, which a turn drops: name it ABTEST_FAKE_", rel, i+1)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
