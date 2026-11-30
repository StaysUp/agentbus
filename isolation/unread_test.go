package isolation

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// A file or a folder the copy still holds that could not be read is not
// gone: a checkpoint of a copy with no private git (a git worktree, a copy
// built from a snapshot) fails rather than record its files as removed,
// which an apply would then carry out in the person's folder. A copy with a
// private git already refuses (TestUnreadableFolderNotRemoved).
func TestWorktreeUnreadableNotRemoved(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	for name, lock := range map[string]string{"a file": "data/seed.sql", "a folder": "data"} {
		t.Run(name, func(t *testing.T) {
			repo := t.TempDir()
			fixture(t, repo, map[string]string{"a.txt": "a0", "data/seed.sql": "insert\n"})
			for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "c"}} {
				if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v %s", args, err, out)
				}
			}
			b, s := open(t, Git, repo)
			if s.hasShadow() {
				t.Skip("the git backend now keeps a private git")
			}
			// The turn edits a.txt, and leaves data, or the file in it, closed
			// to the runner (a container that took the folder as its own).
			fixture(t, s.Dir, map[string]string{"a.txt": "a1"})
			locked := filepath.Join(s.Dir, filepath.FromSlash(lock))
			if err := os.Chmod(locked, 0); err != nil {
				t.Fatal(err)
			}
			defer os.Chmod(locked, 0o755)
			c, err := b.Checkpoint(s, "t1")
			if err == nil {
				os.Chmod(locked, 0o755)
				if cs := changeset(t, s, c.Name); cs["data/seed.sql"] {
					if _, aerr := applyIn(t, s, repo, Base, c.Name); aerr == nil {
						if _, serr := os.Stat(filepath.Join(repo, "data", "seed.sql")); serr != nil {
							t.Errorf("an apply removed data/seed.sql from the person's folder: %v", serr)
						}
					}
					t.Error("a file the copy still holds was recorded as removed")
				}
				t.Fatalf("a checkpoint over what could not be read: %+v, want an error", c)
			}
			// Once it can be read again, the next checkpoint records the turn's
			// work and nothing removed.
			os.Chmod(locked, 0o755)
			if lock == "data/seed.sql" {
				os.Chmod(locked, 0o644)
			}
			c, err = b.Checkpoint(s, "t2")
			if err != nil {
				t.Fatal(err)
			}
			if cs := changeset(t, s, c.Name); !cs["a.txt"] || cs["data/seed.sql"] {
				t.Fatalf("changeset after it could be read again: %v, want a.txt only", cs)
			}
		})
	}
}
