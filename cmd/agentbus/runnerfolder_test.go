package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/staysup/agentbus/wall"
)

// The runner's folder is AGENTBUS_RUNNER_HOME, else XDG_DATA_HOME's
// agentbus-runner, else ~/.local/share/agentbus-runner. AGENTBUS_HOME,
// control's folder, never changes it.
func TestRunnerFolder(t *testing.T) {
	t.Parallel()
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	for _, c := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{"AGENTBUS_RUNNER_HOME": "/r", "AGENTBUS_HOME": "/a", "XDG_DATA_HOME": "/x", "HOME": "/h"}, "/r"},
		{map[string]string{"AGENTBUS_HOME": "/a", "XDG_DATA_HOME": "/x", "HOME": "/h"}, "/x/agentbus-runner"},
		{map[string]string{"AGENTBUS_HOME": "/a", "HOME": "/h"}, "/h/.local/share/agentbus-runner"},
	} {
		if got, err := runnerFolder(env(c.env)); err != nil || got != c.want {
			t.Errorf("%v: %q %v, want %q", c.env, got, err, c.want)
		}
	}
	for _, h := range []string{"~/agentbus-runner", "runner", "./r"} {
		got, err := runnerFolder(env(map[string]string{"AGENTBUS_RUNNER_HOME": h, "HOME": "/h"}))
		if got != "" || err == nil || !strings.HasPrefix(err.Error(), "AGENTBUS_RUNNER_HOME must be an absolute path, and "+strconv.Quote(h)) {
			t.Errorf("AGENTBUS_RUNNER_HOME=%s: %q %v, want a refusal", h, got, err)
		}
	}
}

// The tree: state/ and work/, copies and the two kinds of homes in work/,
// each a folder of its own.
func TestMakeWork(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	homes, err := makeWork(workOf(root))
	if err != nil {
		t.Fatal(err)
	}
	if homes != filepath.Join(root, "work", "homes", "sessions") {
		t.Fatalf("session homes at %s", homes)
	}
	for _, d := range []string{"work/copies", "work/homes/sessions", "work/homes/agents"} {
		if fi, err := os.Stat(filepath.Join(root, d)); err != nil || !fi.IsDir() {
			t.Errorf("%s: %v", d, err)
		}
	}
	if stateOf(root) != filepath.Join(root, "state") {
		t.Fatalf("state at %s", stateOf(root))
	}
	// A file where a folder goes stops it: no turn's home is ever a file.
	other := t.TempDir()
	if err := os.MkdirAll(filepath.Join(other, "work", "homes"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "work", "homes", "sessions"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := makeWork(workOf(other)); err == nil {
		t.Fatal("a file at homes/sessions was taken for the folder")
	}
}

// A wall refused for a folder in one the wall hides says what to do, in
// fixed words; any other refusal keeps its own.
func TestWallErrorNamesAFolderInAHiddenOne(t *testing.T) {
	t.Parallel()
	if got := wallError(fmt.Errorf("built: %w", wall.ErrInData)).Error(); !strings.Contains(got, "set AGENTBUS_RUNNER_HOME to a folder outside AGENTBUS_HOME") {
		t.Errorf("a folder in a hidden one: %q", got)
	}
	if got := wallError(fmt.Errorf("private folder: %w", wall.ErrPattern)); got != wall.ErrPattern {
		t.Errorf("a path srt reads as a pattern: %v", got)
	}
	if got := wallError(errors.New("anything")).Error(); got != "its settings could not be written" {
		t.Errorf("another refusal: %q", got)
	}
}
