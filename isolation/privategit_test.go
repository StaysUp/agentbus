package isolation

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Once the runner names a git program (UsePrivateGit, the tools bundle's),
// the private repo runs that one, with its own variables, for the copy and
// its checkpoints: never the git on PATH. Here the program is a stand-in
// that notes each run and its variable, then runs the real git.
func TestPrivateRepoRunsTheNamedGit(t *testing.T) {
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on PATH")
	}
	dir := t.TempDir()
	notes := filepath.Join(dir, "runs")
	program := filepath.Join(dir, "own-git")
	script := "#!/bin/sh\nprintf '%s %s\\n' \"$AGENTBUS_OWN_GIT\" \"$*\" >> '" + notes + "'\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	was := privateGitProgram.Load()
	UsePrivateGit(program, []string{"AGENTBUS_OWN_GIT=bundle"})
	t.Cleanup(func() { privateGitProgram.Store(was) })

	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "a1"})
	b, s := open(t, Copy, src)
	if !s.hasShadow() {
		t.Fatal("the copy made no private repo")
	}
	fixture(t, s.Dir, map[string]string{"a.txt": "a2"})
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	if !changeset(t, s, "t1")["a.txt"] {
		t.Fatal("the checkpoint does not hold the edit")
	}
	b2, err := os.ReadFile(notes)
	if err != nil {
		t.Fatalf("the named git never ran: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(b2)), "\n")
	var inits int
	for _, l := range lines {
		if !strings.HasPrefix(l, "bundle ") {
			t.Fatalf("a run without the program's own variable: %q", l)
		}
		if strings.Contains(l, " init ") {
			inits++
		}
	}
	if inits != 1 || len(lines) < 3 {
		t.Fatalf("runs of the named git: %q", lines)
	}
}
