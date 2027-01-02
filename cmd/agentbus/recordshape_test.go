package main

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// The refusal names its program by a path the person can run, since the folder an
// install puts it in is often not on PATH.
func TestUpgradeProgramIsNamedByItsPath(t *testing.T) {
	dir := t.TempDir()
	bin, tool := filepath.Join(dir, "agentbus"), filepath.Join(dir, "upgrade080")
	for _, b := range []string{bin, ""} {
		if got := upgradeProgram("upgrade080", b); got != "upgrade080" {
			t.Errorf("none beside %q: %s, want the bare name", b, got)
		}
	}
	if err := os.WriteFile(tool, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := upgradeProgram("upgrade080", bin); got != strconv.Quote(tool) {
		t.Errorf("one beside it: %s, want %q", got, tool)
	}
}
