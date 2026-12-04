package isolation

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// A worktree's file has the folder's permission bits, the ones git cannot
// store too (0600, 0700): git writes it 0644 or 0755 and git status does not
// list the difference, so the Base once recorded a mode the folder never had,
// and an apply of a turn's edit to such a file was refused as changed in the
// folder, though no one had touched it.
func TestWorktreeKeepsFolderModes(t *testing.T) {
	repo := t.TempDir()
	fixture(t, repo, map[string]string{"a.txt": "a0", "secret.env": "KEY=1\n", "bin/deploy.sh": "#!/bin/sh\n"})
	if err := os.Chmod(filepath.Join(repo, "secret.env"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(repo, "bin", "deploy.sh"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "c"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	b, s := open(t, Git, repo)
	for rel, want := range map[string]os.FileMode{"secret.env": 0o600, "bin/deploy.sh": 0o700, "a.txt": 0o644} {
		fi, err := os.Stat(filepath.Join(s.Dir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != want {
			t.Errorf("the worktree's %s has mode %04o, the folder's has %04o", rel, got, want)
		}
	}
	// The turn edits both; nothing in the folder changes meanwhile.
	for rel, body := range map[string]string{"secret.env": "KEY=2\n", "bin/deploy.sh": "#!/bin/sh\necho deploy\n"} {
		p := filepath.Join(s.Dir, filepath.FromSlash(rel))
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), fi.Mode().Perm()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	if _, err := applyIn(t, s, repo, Base, "t1"); err != nil {
		t.Fatalf("apply of a turn's edits to an untouched folder: %v", err)
	}
	if got := read(t, filepath.Join(repo, "secret.env")); got != "KEY=2\n" {
		t.Errorf("secret.env after apply = %q", got)
	}
	if fi, err := os.Stat(filepath.Join(repo, "secret.env")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("secret.env after apply has mode %v, want 0600 kept", fi.Mode().Perm())
	}
}
