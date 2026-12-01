package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// New copies go beside the data folder, never in it, so a Copy turn's wall
// denies the data folder whole; the folders earlier builds made copies in
// are still read, so an open copy is found where it is and never moved.
func TestCopyDirsBesideTheDataFolder(t *testing.T) {
	home := filepath.Join(t.TempDir(), "agentbus")
	workdir, old := copyDirs(home + "/")
	if workdir != home+"-copies" {
		t.Fatalf("new copies go to %s, want %s-copies", workdir, home)
	}
	if strings.HasPrefix(workdir, home+"/") {
		t.Fatalf("new copies %s are inside the data folder %s", workdir, home)
	}
	want := []string{filepath.Join(home, "sessions"), filepath.Join(home, "worktrees")}
	if len(old) != 2 || old[0] != want[0] || old[1] != want[1] {
		t.Fatalf("older copy folders %q, want %q", old, want)
	}
}
