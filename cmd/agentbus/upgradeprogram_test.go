package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/staysup/agentbus/queue"
)

// A start refuses a data folder of another release and says the one thing to do:
// the program for 0.7.4's, 0.7.4 first for an older one, and neither for a later
// one's. A new folder, and one of this release, start.
func TestAnotherReleasesFolderIsRefused(t *testing.T) {
	home := t.TempDir()
	if err := upgraded(home); err != nil {
		t.Fatalf("a new folder: %v", err)
	}
	path := filepath.Join(home, "jobs.db")
	q, err := queue.Open(path, nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	q.Close()
	if err := upgraded(home); err != nil {
		t.Fatalf("a folder of this release: %v", err)
	}
	for shape, want := range map[string]string{"0.7.4": "run upgrade075, which comes with this release", "0.7.3": "install 0.7.4 and run its upgrade074", "": "install 0.7.4 and run its upgrade074", "0.9.0": "start the release that wrote it"} {
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Exec(`DELETE FROM meta WHERE key = 'shape'`)
		if err == nil && shape != "" {
			_, err = db.Exec(`INSERT INTO meta(key, value) VALUES ('shape', ?)`, shape)
		}
		db.Close()
		if err != nil {
			t.Fatal(err)
		}
		if err := upgraded(home); err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), home) {
			t.Errorf("a folder of shape %q: %v, want %q", shape, err, want)
		}
	}
}

// The refusal names upgrade075 by a path the person can run, since the folder
// an install puts it in is often not on PATH.
func TestUpgradeProgramIsNamedByItsPath(t *testing.T) {
	dir := t.TempDir()
	bin, tool := filepath.Join(dir, "agentbus"), filepath.Join(dir, "upgrade075")
	for _, b := range []string{bin, ""} {
		if got := upgradeProgram(b); got != "upgrade075" {
			t.Errorf("none beside %q: %s, want the bare name", b, got)
		}
	}
	if err := os.WriteFile(tool, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := upgradeProgram(bin); got != strconv.Quote(tool) {
		t.Errorf("one beside it: %s, want %q", got, tool)
	}
}
