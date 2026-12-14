//go:build integration

package isolation

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"github.com/staysup/agentbus/testwait"
)

// A .git file or commondir inside a copy that resolves outside the copy must
// not be followed at checkpoint time: the checkpoint runs in AgentBus's own
// process outside the wall, so following it would read another repo's config,
// index and info/exclude. Treated as a plain file, the folder stays under the
// enclosing repo and its files are the work like any others.
func TestGitdirOutsideCopyIsNotFollowed(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, copyDir, otherGit string)
		want  []string
	}{
		{
			name: "absolute",
			setup: func(t *testing.T, copyDir, otherGit string) {
				fixture(t, copyDir, map[string]string{
					"sub/.git":        "gitdir: " + otherGit + "\n",
					"sub/visible.txt": "v\n",
					"sub/hidden.txt":  "h\n",
					"sub/ignored.tmp": "i\n",
				})
			},
			want: []string{"sub/hidden.txt", "sub/visible.txt"},
		},
		{
			name: "relative escape",
			setup: func(t *testing.T, copyDir, otherGit string) {
				rel, err := filepath.Rel(filepath.Join(copyDir, "sub"), otherGit)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.HasPrefix(rel, "..") {
					t.Fatalf("expected escaping relative path, got %q", rel)
				}
				fixture(t, copyDir, map[string]string{
					"sub/.git":        "gitdir: " + rel + "\n",
					"sub/visible.txt": "v\n",
					"sub/hidden.txt":  "h\n",
					"sub/ignored.tmp": "i\n",
				})
			},
			want: []string{"sub/hidden.txt", "sub/visible.txt"},
		},
		{
			name: "symlink out",
			setup: func(t *testing.T, copyDir, otherGit string) {
				if err := os.Symlink(otherGit, filepath.Join(copyDir, "link")); err != nil {
					t.Fatal(err)
				}
				fixture(t, copyDir, map[string]string{
					"sub/.git":        "gitdir: ../link\n",
					"sub/visible.txt": "v\n",
					"sub/hidden.txt":  "h\n",
					"sub/ignored.tmp": "i\n",
				})
			},
			want: []string{"link", "sub/hidden.txt", "sub/visible.txt"},
		},
		{
			name: "commondir out",
			setup: func(t *testing.T, copyDir, otherGit string) {
				fixture(t, copyDir, map[string]string{
					"sub/.git/commondir": otherGit + "\n",
					"sub/visible.txt":    "v\n",
					"sub/hidden.txt":     "h\n",
				})
			},
			want: []string{"sub/hidden.txt", "sub/visible.txt"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := t.TempDir()
			commitIn(t, src, map[string]string{".gitignore": "*.tmp\n", "a.txt": "a1\n"})
			other := t.TempDir()
			commitIn(t, other, map[string]string{"private.txt": "x\n"})
			fixture(t, other, map[string]string{".git/info/exclude": "hidden.txt\n"})
			b, s := open(t, Copy, src)
			tc.setup(t, s.Dir, filepath.Join(other, ".git"))
			if _, err := b.Checkpoint(s, "t1"); err != nil {
				t.Fatal(err)
			}
			if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("changeset: %v, want %v", got, tc.want)
			}
		})
	}
}

// Control: a .git file whose gitdir stays inside the copy is still followed.
func TestGitdirInsideCopyIsFollowed(t *testing.T) {
	for _, relative := range []bool{false, true} {
		name := "absolute"
		if relative {
			name = "relative"
		}
		t.Run(name, func(t *testing.T) {
			src := t.TempDir()
			commitIn(t, src, map[string]string{"a.txt": "a1\n"})
			b, s := open(t, Copy, src)
			inner := filepath.Join(s.Dir, "innerrepo")
			commitIn(t, inner, map[string]string{"x.txt": "x\n"})
			fixture(t, inner, map[string]string{".git/info/exclude": "hidden.txt\n"})
			target := filepath.Join(inner, ".git")
			if relative {
				target = "../innerrepo/.git"
			}
			fixture(t, s.Dir, map[string]string{
				"sub/.git":        "gitdir: " + target + "\n",
				"sub/visible.txt": "v\n",
				"sub/hidden.txt":  "h\n",
			})
			if _, err := b.Checkpoint(s, "t1"); err != nil {
				t.Fatal(err)
			}
			want := []string{"innerrepo/x.txt", "sub/visible.txt"}
			if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, want) {
				t.Fatalf("changeset: %v, want %v", got, want)
			}
		})
	}
}

// Replacing the top .git of a submodule copy with a .git file naming a repo
// outside the copy does not follow that repo; the rules kept at Open still
// stand in.
func TestTopOutsideGitdirFallsBackToSaved(t *testing.T) {
	_, sub := subRepo(t)
	fixture(t, gitDirOf(sub), map[string]string{"info/exclude": "sub-ignored.txt\n"})
	other := t.TempDir()
	commitIn(t, other, map[string]string{"private.txt": "x\n"})
	fixture(t, other, map[string]string{".git/info/exclude": "hidden.txt\n"})
	b, s := open(t, Copy, sub)
	if err := os.RemoveAll(filepath.Join(s.Dir, ".git")); err != nil {
		t.Fatal(err)
	}
	fixture(t, s.Dir, map[string]string{
		".git":            "gitdir: " + filepath.Join(other, ".git") + "\n",
		"sub-ignored.txt": "s\n",
		"hidden.txt":      "h\n",
	})
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	want := []string{"hidden.txt"}
	if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, want) {
		t.Fatalf("changeset: %v, want %v", got, want)
	}
}

// A core.excludesFile set by a repo config inside the copy that resolves
// outside the copy (absolute, escaping relative path, or symlink out) must not
// be read at checkpoint time, and is treated as no excludes file (not falling
// back to the user's global excludes).
func TestExcludesFileOutsideCopyIsNotRead(t *testing.T) {
	cases := []struct {
		name   string
		target func(t *testing.T, copyDir, outsideFile string) string
		want   []string
	}{
		{
			name: "absolute",
			target: func(t *testing.T, copyDir, outsideFile string) string {
				return outsideFile
			},
			want: []string{"innerrepo/x.txt", "sub/hidden.txt", "sub/notes.log", "sub/visible.txt"},
		},
		{
			name: "relative escape",
			target: func(t *testing.T, copyDir, outsideFile string) string {
				rel, err := filepath.Rel(filepath.Join(copyDir, "sub"), outsideFile)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.HasPrefix(rel, "..") {
					t.Fatalf("expected escaping relative path, got %q", rel)
				}
				return rel
			},
			want: []string{"innerrepo/x.txt", "sub/hidden.txt", "sub/notes.log", "sub/visible.txt"},
		},
		{
			name: "symlink out",
			target: func(t *testing.T, copyDir, outsideFile string) string {
				if err := os.Symlink(outsideFile, filepath.Join(copyDir, "exlink")); err != nil {
					t.Fatal(err)
				}
				return "../exlink"
			},
			want: []string{"exlink", "innerrepo/x.txt", "sub/hidden.txt", "sub/notes.log", "sub/visible.txt"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			excludesHome(t)
			src := t.TempDir()
			commitIn(t, src, map[string]string{"a.txt": "a1\n"})
			outsideDir := t.TempDir()
			fixture(t, outsideDir, map[string]string{"excludes": "hidden.txt\n"})
			outsideFile := filepath.Join(outsideDir, "excludes")
			b, s := open(t, Copy, src)
			inner := filepath.Join(s.Dir, "innerrepo")
			commitIn(t, inner, map[string]string{"x.txt": "x\n"})
			gitDo(t, inner, "config", "core.excludesFile", tc.target(t, s.Dir, outsideFile))
			fixture(t, s.Dir, map[string]string{
				"sub/.git":        "gitdir: ../innerrepo/.git\n",
				"sub/visible.txt": "v\n",
				"sub/hidden.txt":  "h\n",
				"sub/notes.log":   "n\n",
			})
			if _, err := b.Checkpoint(s, "t1"); err != nil {
				t.Fatal(err)
			}
			if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("changeset: %v, want %v", got, tc.want)
			}
		})
	}
}

// Control: a core.excludesFile set by a repo config inside the copy that stays
// inside the copy still applies.
func TestExcludesFileInsideCopyApplies(t *testing.T) {
	for _, relative := range []bool{false, true} {
		name := "absolute"
		if relative {
			name = "relative"
		}
		t.Run(name, func(t *testing.T) {
			src := t.TempDir()
			commitIn(t, src, map[string]string{"a.txt": "a1\n"})
			b, s := open(t, Copy, src)
			fixture(t, s.Dir, map[string]string{"local-excludes": "hidden.txt\n"})
			inner := filepath.Join(s.Dir, "innerrepo")
			commitIn(t, inner, map[string]string{"x.txt": "x\n"})
			target := filepath.Join(s.Dir, "local-excludes")
			if relative {
				target = "../local-excludes"
			}
			gitDo(t, inner, "config", "core.excludesFile", target)
			fixture(t, s.Dir, map[string]string{
				"sub/.git":        "gitdir: ../innerrepo/.git\n",
				"sub/visible.txt": "v\n",
				"sub/hidden.txt":  "h\n",
			})
			if _, err := b.Checkpoint(s, "t1"); err != nil {
				t.Fatal(err)
			}
			want := []string{"innerrepo/x.txt", "local-excludes", "sub/visible.txt"}
			if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, want) {
				t.Fatalf("changeset: %v, want %v", got, want)
			}
		})
	}
}

// Leaf files inside an in-copy .git folder (info/exclude, config,
// config.worktree, index, sharedindex.*, commondir) that are symlinks
// resolving outside the copy must not be read at checkpoint time and are
// treated as absent.
func TestGitLeafSymlinksOutsideCopyAreNotRead(t *testing.T) {
	setupRepos := func(t *testing.T) (Backend, *Space, string) {
		t.Helper()
		src := t.TempDir()
		commitIn(t, src, map[string]string{"a.txt": "a1\n"})
		other := t.TempDir()
		commitIn(t, other, map[string]string{".gitignore": "*.local\n", "private.txt": "x\n"})
		fixture(t, other, map[string]string{"tracked.local": "t1\n"})
		gitDo(t, other, "add", "-f", "tracked.local")
		gitDo(t, other, "commit", "-q", "-m", "track local")
		fixture(t, other, map[string]string{
			".git/info/exclude":    "from-info.txt\n",
			".git/config.worktree": "[core]\n\texcludesFile = local-wt\n",
		})
		gitDo(t, other, "config", "core.excludesFile", "local-ex")
		b, s := open(t, Copy, src)
		return b, s, other
	}

	t.Run("all leaf symlinks", func(t *testing.T) {
		b, s, other := setupRepos(t)
		otherGit := filepath.Join(other, ".git")
		subGit := filepath.Join(s.Dir, "sub", ".git")
		if err := os.MkdirAll(filepath.Join(subGit, "info"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(otherGit, "info", "exclude"), filepath.Join(subGit, "info", "exclude")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(otherGit, "config"), filepath.Join(subGit, "config")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(otherGit, "index"), filepath.Join(subGit, "index")); err != nil {
			t.Fatal(err)
		}
		fixture(t, s.Dir, map[string]string{
			"sub/.gitignore":    "*.local\n",
			"sub/local-ex":      "from-cfg.txt\n",
			"sub/visible.txt":   "v\n",
			"sub/from-info.txt": "i\n",
			"sub/from-cfg.txt":  "c\n",
			"sub/tracked.local": "t\n",
		})
		if _, err := b.Checkpoint(s, "t1"); err != nil {
			t.Fatal(err)
		}
		want := []string{"sub/.gitignore", "sub/from-cfg.txt", "sub/from-info.txt", "sub/local-ex", "sub/visible.txt"}
		if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, want) {
			t.Fatalf("changeset: %v, want %v", got, want)
		}
	})

	t.Run("info/exclude symlink out", func(t *testing.T) {
		b, s, other := setupRepos(t)
		subGit := filepath.Join(s.Dir, "sub", ".git")
		if err := os.MkdirAll(filepath.Join(subGit, "info"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(other, ".git", "info", "exclude"), filepath.Join(subGit, "info", "exclude")); err != nil {
			t.Fatal(err)
		}
		fixture(t, s.Dir, map[string]string{
			"sub/visible.txt":   "v\n",
			"sub/from-info.txt": "i\n",
		})
		if _, err := b.Checkpoint(s, "t1"); err != nil {
			t.Fatal(err)
		}
		want := []string{"sub/from-info.txt", "sub/visible.txt"}
		if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, want) {
			t.Fatalf("changeset: %v, want %v", got, want)
		}
	})

	t.Run("info dir symlink out", func(t *testing.T) {
		b, s, other := setupRepos(t)
		subGit := filepath.Join(s.Dir, "sub", ".git")
		if err := os.MkdirAll(subGit, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(other, ".git", "info"), filepath.Join(subGit, "info")); err != nil {
			t.Fatal(err)
		}
		fixture(t, s.Dir, map[string]string{
			"sub/visible.txt":   "v\n",
			"sub/from-info.txt": "i\n",
		})
		if _, err := b.Checkpoint(s, "t1"); err != nil {
			t.Fatal(err)
		}
		want := []string{"sub/from-info.txt", "sub/visible.txt"}
		if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, want) {
			t.Fatalf("changeset: %v, want %v", got, want)
		}
	})

	t.Run("config symlink out", func(t *testing.T) {
		b, s, other := setupRepos(t)
		subGit := filepath.Join(s.Dir, "sub", ".git")
		if err := os.MkdirAll(subGit, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(other, ".git", "config"), filepath.Join(subGit, "config")); err != nil {
			t.Fatal(err)
		}
		fixture(t, s.Dir, map[string]string{
			"sub/local-ex":     "from-cfg.txt\n",
			"sub/visible.txt":  "v\n",
			"sub/from-cfg.txt": "c\n",
		})
		if _, err := b.Checkpoint(s, "t1"); err != nil {
			t.Fatal(err)
		}
		want := []string{"sub/from-cfg.txt", "sub/local-ex", "sub/visible.txt"}
		if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, want) {
			t.Fatalf("changeset: %v, want %v", got, want)
		}
	})

	t.Run("config.worktree symlink out", func(t *testing.T) {
		b, s, other := setupRepos(t)
		subGit := filepath.Join(s.Dir, "sub", ".git")
		if err := os.MkdirAll(subGit, 0o755); err != nil {
			t.Fatal(err)
		}
		fixture(t, s.Dir, map[string]string{
			"sub/.git/config": "[core]\n\trepositoryformatversion = 1\n[extensions]\n\tworktreeConfig = true\n",
			"sub/local-wt":    "from-wt.txt\n",
			"sub/visible.txt": "v\n",
			"sub/from-wt.txt": "w\n",
		})
		if err := os.Symlink(filepath.Join(other, ".git", "config.worktree"), filepath.Join(subGit, "config.worktree")); err != nil {
			t.Fatal(err)
		}
		if _, err := b.Checkpoint(s, "t1"); err != nil {
			t.Fatal(err)
		}
		want := []string{"sub/from-wt.txt", "sub/local-wt", "sub/visible.txt"}
		if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, want) {
			t.Fatalf("changeset: %v, want %v", got, want)
		}
	})

	t.Run("index symlink out", func(t *testing.T) {
		b, s, other := setupRepos(t)
		subGit := filepath.Join(s.Dir, "sub", ".git")
		if err := os.MkdirAll(subGit, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(other, ".git", "index"), filepath.Join(subGit, "index")); err != nil {
			t.Fatal(err)
		}
		fixture(t, s.Dir, map[string]string{
			"sub/.gitignore":    "*.local\n",
			"sub/visible.txt":   "v\n",
			"sub/tracked.local": "t\n",
		})
		if _, err := b.Checkpoint(s, "t1"); err != nil {
			t.Fatal(err)
		}
		want := []string{"sub/.gitignore", "sub/visible.txt"}
		if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, want) {
			t.Fatalf("changeset: %v, want %v", got, want)
		}
	})

	t.Run("sharedindex symlink out", func(t *testing.T) {
		b, s, other := setupRepos(t)
		gitDo(t, other, "update-index", "--split-index")
		shared := sharedIndexFiles(t, filepath.Join(other, ".git"))
		subGit := filepath.Join(s.Dir, "sub", ".git")
		if err := os.MkdirAll(subGit, 0o755); err != nil {
			t.Fatal(err)
		}
		idxBytes, err := os.ReadFile(filepath.Join(other, ".git", "index"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(subGit, "index"), idxBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		for _, f := range shared {
			if err := os.Symlink(f, filepath.Join(subGit, filepath.Base(f))); err != nil {
				t.Fatal(err)
			}
		}
		fixture(t, s.Dir, map[string]string{
			"sub/.gitignore":    "*.local\n",
			"sub/visible.txt":   "v\n",
			"sub/tracked.local": "t\n",
		})
		if _, err := b.Checkpoint(s, "t1"); !errors.Is(err, errIndex) {
			t.Fatalf("Checkpoint error = %v, want errIndex", err)
		}
	})

	t.Run("sharedindex symlink out under glob folder", func(t *testing.T) {
		b, s, other := setupRepos(t)
		gitDo(t, other, "update-index", "--split-index")
		shared := sharedIndexFiles(t, filepath.Join(other, ".git"))
		subGit := filepath.Join(s.Dir, "sub[1]", ".git")
		if err := os.MkdirAll(subGit, 0o755); err != nil {
			t.Fatal(err)
		}
		idxBytes, err := os.ReadFile(filepath.Join(other, ".git", "index"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(subGit, "index"), idxBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		for _, f := range shared {
			if err := os.Symlink(f, filepath.Join(subGit, filepath.Base(f))); err != nil {
				t.Fatal(err)
			}
		}
		fixture(t, s.Dir, map[string]string{
			"sub[1]/.gitignore":    "*.local\n",
			"sub[1]/visible.txt":   "v\n",
			"sub[1]/tracked.local": "t\n",
		})
		if _, err := b.Checkpoint(s, "t1"); !errors.Is(err, errIndex) {
			t.Fatalf("Checkpoint error = %v, want errIndex", err)
		}
	})

	t.Run("commondir symlink out", func(t *testing.T) {
		b, s, other := setupRepos(t)
		inner := filepath.Join(s.Dir, "innerrepo")
		commitIn(t, inner, map[string]string{"x.txt": "x\n"})
		fixture(t, inner, map[string]string{".git/info/exclude": "from-common.txt\n"})
		outCommon := filepath.Join(other, "commondir-file")
		if err := os.WriteFile(outCommon, []byte("../../innerrepo/.git\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		subGit := filepath.Join(s.Dir, "sub", ".git")
		if err := os.MkdirAll(subGit, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outCommon, filepath.Join(subGit, "commondir")); err != nil {
			t.Fatal(err)
		}
		fixture(t, s.Dir, map[string]string{
			"sub/visible.txt":     "v\n",
			"sub/from-common.txt": "c\n",
		})
		if _, err := b.Checkpoint(s, "t1"); err != nil {
			t.Fatal(err)
		}
		want := []string{"innerrepo/x.txt", "sub/from-common.txt", "sub/visible.txt"}
		if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, want) {
			t.Fatalf("changeset: %v, want %v", got, want)
		}
	})
}

// Control: leaf files inside an in-copy .git folder (including symlinks that
// stay inside the copy) are still read.
func TestGitLeafSymlinksInsideCopyAreRead(t *testing.T) {
	src := t.TempDir()
	commitIn(t, src, map[string]string{"a.txt": "a1\n"})
	b, s := open(t, Copy, src)
	inner := filepath.Join(s.Dir, "innerrepo")
	commitIn(t, inner, map[string]string{".gitignore": "*.local\n", "x.txt": "x\n"})
	fixture(t, inner, map[string]string{"tracked.local": "t1\n"})
	gitDo(t, inner, "add", "-f", "tracked.local")
	gitDo(t, inner, "commit", "-q", "-m", "track local")
	fixture(t, inner, map[string]string{".git/info/exclude": "from-info.txt\n"})
	gitDo(t, inner, "config", "core.excludesFile", "local-ex")

	innerGit := filepath.Join(inner, ".git")
	subGit := filepath.Join(s.Dir, "sub", ".git")
	if err := os.MkdirAll(filepath.Join(subGit, "info"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(innerGit, "info", "exclude"), filepath.Join(subGit, "info", "exclude")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(innerGit, "config"), filepath.Join(subGit, "config")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(innerGit, "index"), filepath.Join(subGit, "index")); err != nil {
		t.Fatal(err)
	}
	fixture(t, s.Dir, map[string]string{
		"sub/.gitignore":    "*.local\n",
		"sub/local-ex":      "from-cfg.txt\n",
		"sub/visible.txt":   "v\n",
		"sub/from-info.txt": "i\n",
		"sub/from-cfg.txt":  "c\n",
		"sub/tracked.local": "t\n",
	})
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	want := []string{"innerrepo/.gitignore", "innerrepo/tracked.local", "innerrepo/x.txt", "sub/.gitignore", "sub/local-ex", "sub/tracked.local", "sub/visible.txt"}
	if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, want) {
		t.Fatalf("changeset: %v, want %v", got, want)
	}
}

// Deterministic TOCTOU test: swapping a regular in-copy metadata file to a
// symlink pointing outside the copy between path resolution and read must never
// let the checkpoint (or its git child process) read the outside target.
func TestGitMetaRaceSwapOutsideCopyIsNotRead(t *testing.T) {
	swapTo := func(t *testing.T, targetPath, outsideTarget string) {
		t.Helper()
		var swapped bool
		var swapErr error
		prev := metaReadHook
		metaReadHook = func(p string) {
			if !swapped && swapErr == nil && p == targetPath {
				if err := os.Remove(p); err != nil {
					swapErr = err
					return
				}
				if err := os.Symlink(outsideTarget, p); err != nil {
					swapErr = err
					return
				}
				swapped = true
			}
		}
		t.Cleanup(func() {
			metaReadHook = prev
			if swapErr != nil {
				t.Errorf("swap %s -> %s: %v", targetPath, outsideTarget, swapErr)
			} else if !swapped {
				t.Errorf("metaReadHook did not fire for %s", targetPath)
			}
		})
	}

	setupOther := func(t *testing.T) (Backend, *Space, string) {
		t.Helper()
		src := t.TempDir()
		commitIn(t, src, map[string]string{"a.txt": "a1\n"})
		other := t.TempDir()
		commitIn(t, other, map[string]string{".gitignore": "*.local\n", "private.txt": "x\n"})
		fixture(t, other, map[string]string{"tracked.local": "t1\n"})
		gitDo(t, other, "add", "-f", "tracked.local")
		gitDo(t, other, "commit", "-q", "-m", "track local")
		fixture(t, other, map[string]string{
			".git/info/exclude":    "from-info.txt\n",
			".git/config.worktree": "[core]\n\texcludesFile = local-wt\n",
			"outside-excludes":     "from-ex.txt\n",
		})
		gitDo(t, other, "config", "core.excludesFile", "local-cfg")
		b, s := open(t, Copy, src)
		return b, s, other
	}

	t.Run("dotgit file", func(t *testing.T) {
		b, s, other := setupOther(t)
		inner := filepath.Join(s.Dir, "innerrepo")
		commitIn(t, inner, map[string]string{"x.txt": "x\n"})
		fixture(t, inner, map[string]string{".git/info/exclude": "from-dotgit.txt\n"})
		outDotGit := filepath.Join(other, "dotgit-file")
		if err := os.WriteFile(outDotGit, []byte("gitdir: "+filepath.Join(inner, ".git")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		fixture(t, s.Dir, map[string]string{
			"sub/.git":            "gitdir: .\n",
			"sub/visible.txt":     "v\n",
			"sub/from-dotgit.txt": "d\n",
		})
		swapTo(t, filepath.Join(s.Dir, "sub", ".git"), outDotGit)
		if _, err := b.Checkpoint(s, "t1"); err != nil {
			t.Fatal(err)
		}
		want := []string{"innerrepo/x.txt", "sub/from-dotgit.txt", "sub/visible.txt"}
		if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, want) {
			t.Fatalf("changeset: %v, want %v", got, want)
		}
	})

	t.Run("info/exclude", func(t *testing.T) {
		b, s, other := setupOther(t)
		fixture(t, s.Dir, map[string]string{
			"sub/.git/info/exclude": "",
			"sub/visible.txt":       "v\n",
			"sub/from-info.txt":     "i\n",
		})
		swapTo(t, filepath.Join(s.Dir, "sub", ".git", "info", "exclude"), filepath.Join(other, ".git", "info", "exclude"))
		if _, err := b.Checkpoint(s, "t1"); err != nil {
			t.Fatal(err)
		}
		want := []string{"sub/from-info.txt", "sub/visible.txt"}
		if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, want) {
			t.Fatalf("changeset: %v, want %v", got, want)
		}
	})

	t.Run("core.excludesFile", func(t *testing.T) {
		b, s, other := setupOther(t)
		fixture(t, s.Dir, map[string]string{
			"sub/.git/config": "[core]\n\texcludesFile = local-ex\n",
			"sub/local-ex":    "",
			"sub/visible.txt": "v\n",
			"sub/from-ex.txt": "e\n",
		})
		swapTo(t, filepath.Join(s.Dir, "sub", "local-ex"), filepath.Join(other, "outside-excludes"))
		if _, err := b.Checkpoint(s, "t1"); err != nil {
			t.Fatal(err)
		}
		want := []string{"sub/from-ex.txt", "sub/local-ex", "sub/visible.txt"}
		if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, want) {
			t.Fatalf("changeset: %v, want %v", got, want)
		}
	})

	t.Run("config", func(t *testing.T) {
		b, s, other := setupOther(t)
		fixture(t, s.Dir, map[string]string{
			"sub/.git/config":  "",
			"sub/local-cfg":    "from-cfg.txt\n",
			"sub/visible.txt":  "v\n",
			"sub/from-cfg.txt": "c\n",
		})
		swapTo(t, filepath.Join(s.Dir, "sub", ".git", "config"), filepath.Join(other, ".git", "config"))
		if _, err := b.Checkpoint(s, "t1"); err != nil {
			t.Fatal(err)
		}
		want := []string{"sub/from-cfg.txt", "sub/local-cfg", "sub/visible.txt"}
		if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, want) {
			t.Fatalf("changeset: %v, want %v", got, want)
		}
	})

	t.Run("config.worktree", func(t *testing.T) {
		b, s, other := setupOther(t)
		fixture(t, s.Dir, map[string]string{
			"sub/.git/config":          "[core]\n\trepositoryformatversion = 1\n[extensions]\n\tworktreeConfig = true\n",
			"sub/.git/config.worktree": "",
			"sub/local-wt":             "from-wt.txt\n",
			"sub/visible.txt":          "v\n",
			"sub/from-wt.txt":          "w\n",
		})
		swapTo(t, filepath.Join(s.Dir, "sub", ".git", "config.worktree"), filepath.Join(other, ".git", "config.worktree"))
		if _, err := b.Checkpoint(s, "t1"); err != nil {
			t.Fatal(err)
		}
		want := []string{"sub/from-wt.txt", "sub/local-wt", "sub/visible.txt"}
		if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, want) {
			t.Fatalf("changeset: %v, want %v", got, want)
		}
	})

	t.Run("commondir", func(t *testing.T) {
		b, s, other := setupOther(t)
		inner := filepath.Join(s.Dir, "innerrepo")
		commitIn(t, inner, map[string]string{"x.txt": "x\n"})
		fixture(t, inner, map[string]string{".git/info/exclude": "from-common.txt\n"})
		outCommon := filepath.Join(other, "commondir-file")
		if err := os.WriteFile(outCommon, []byte("../../innerrepo/.git\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		fixture(t, s.Dir, map[string]string{
			"sub/.git/commondir":  ".\n",
			"sub/visible.txt":     "v\n",
			"sub/from-common.txt": "c\n",
		})
		swapTo(t, filepath.Join(s.Dir, "sub", ".git", "commondir"), outCommon)
		if _, err := b.Checkpoint(s, "t1"); err != nil {
			t.Fatal(err)
		}
		want := []string{"innerrepo/x.txt", "sub/from-common.txt", "sub/visible.txt"}
		if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, want) {
			t.Fatalf("changeset: %v, want %v", got, want)
		}
	})

	t.Run("index", func(t *testing.T) {
		b, s, other := setupOther(t)
		sub := filepath.Join(s.Dir, "sub")
		commitIn(t, sub, map[string]string{".gitignore": "*.local\n", "visible.txt": "v\n"})
		fixture(t, s.Dir, map[string]string{"sub/tracked.local": "t\n"})
		swapTo(t, filepath.Join(sub, ".git", "index"), filepath.Join(other, ".git", "index"))
		if _, err := b.Checkpoint(s, "t1"); err != nil {
			t.Fatal(err)
		}
		want := []string{"sub/.gitignore", "sub/visible.txt"}
		if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, want) {
			t.Fatalf("changeset: %v, want %v", got, want)
		}
	})

	t.Run("sharedindex", func(t *testing.T) {
		b, s, other := setupOther(t)
		gitDo(t, other, "update-index", "--split-index")
		shared := sharedIndexFiles(t, filepath.Join(other, ".git"))
		subGit := filepath.Join(s.Dir, "sub", ".git")
		if err := os.MkdirAll(subGit, 0o755); err != nil {
			t.Fatal(err)
		}
		idxBytes, err := os.ReadFile(filepath.Join(other, ".git", "index"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(subGit, "index"), idxBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		inCopyShared := filepath.Join(subGit, filepath.Base(shared[0]))
		if err := os.WriteFile(inCopyShared, []byte("placeholder"), 0o644); err != nil {
			t.Fatal(err)
		}
		fixture(t, s.Dir, map[string]string{
			"sub/.gitignore":    "*.local\n",
			"sub/visible.txt":   "v\n",
			"sub/tracked.local": "t\n",
		})
		swapTo(t, inCopyShared, shared[0])
		if _, err := b.Checkpoint(s, "t1"); !errors.Is(err, errIndex) {
			t.Fatalf("Checkpoint error = %v, want errIndex", err)
		}
	})
}

func sharedIndexFiles(t *testing.T, gitDir string) []string {
	t.Helper()
	des, err := os.ReadDir(gitDir)
	if err != nil {
		t.Fatalf("readdir %s: %v", gitDir, err)
	}
	var out []string
	for _, de := range des {
		if strings.HasPrefix(de.Name(), "sharedindex.") {
			out = append(out, filepath.Join(gitDir, de.Name()))
		}
	}
	if len(out) == 0 {
		t.Fatalf("expected sharedindex in %s", gitDir)
	}
	return out
}

func TestGitMetaFIFODoesNotBlock(t *testing.T) {
	t.Run("index", func(t *testing.T) {
		src := t.TempDir()
		commitIn(t, src, map[string]string{"a.txt": "a1\n"})
		b, s := open(t, Copy, src)
		subGit := filepath.Join(s.Dir, "sub", ".git")
		if err := os.MkdirAll(subGit, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(filepath.Join(subGit, "index"), 0o600); err != nil {
			t.Fatal(err)
		}
		fixture(t, s.Dir, map[string]string{"sub/visible.txt": "v\n"})
		done := make(chan error, 1)
		go func() {
			_, err := b.Checkpoint(s, "t1")
			done <- err
		}()
		err := testwait.Recv(t, "checkpoint on FIFO .git/index", done)
		if !errors.Is(err, errIndex) {
			t.Fatalf("Checkpoint error = %v, want errIndex", err)
		}
	})

	t.Run("info/exclude", func(t *testing.T) {
		src := t.TempDir()
		commitIn(t, src, map[string]string{"a.txt": "a1\n"})
		b, s := open(t, Copy, src)
		infoDir := filepath.Join(s.Dir, "sub", ".git", "info")
		if err := os.MkdirAll(infoDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(filepath.Join(infoDir, "exclude"), 0o600); err != nil {
			t.Fatal(err)
		}
		fixture(t, s.Dir, map[string]string{"sub/visible.txt": "v\n"})
		done := make(chan error, 1)
		go func() {
			_, err := b.Checkpoint(s, "t1")
			done <- err
		}()
		if err := testwait.Recv(t, "checkpoint on FIFO info/exclude", done); err != nil {
			t.Fatalf("Checkpoint error = %v, want nil", err)
		}
		want := []string{"sub/visible.txt"}
		if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, want) {
			t.Fatalf("changeset: %v, want %v", got, want)
		}
	})

	t.Run("info/exclude with writer", func(t *testing.T) {
		src := t.TempDir()
		commitIn(t, src, map[string]string{"a.txt": "a1\n"})
		b, s := open(t, Copy, src)
		infoDir := filepath.Join(s.Dir, "sub", ".git", "info")
		if err := os.MkdirAll(infoDir, 0o755); err != nil {
			t.Fatal(err)
		}
		fifo := filepath.Join(infoDir, "exclude")
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatal(err)
		}
		// Keep a writer open with no EOF: reading the FIFO would block unless
		// non-regular files are refused after fstat.
		w, err := os.OpenFile(fifo, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()
		fixture(t, s.Dir, map[string]string{"sub/visible.txt": "v\n"})
		done := make(chan error, 1)
		go func() {
			_, err := b.Checkpoint(s, "t1")
			done <- err
		}()
		if err := testwait.Recv(t, "checkpoint on open FIFO info/exclude", done); err != nil {
			t.Fatalf("Checkpoint error = %v, want nil", err)
		}
		want := []string{"sub/visible.txt"}
		if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, want) {
			t.Fatalf("changeset: %v, want %v", got, want)
		}
	})
}

func TestGitSharedIndexStrayEntryIgnored(t *testing.T) {
	setupSub := func(t *testing.T) (Backend, *Space, string) {
		t.Helper()
		src := t.TempDir()
		commitIn(t, src, map[string]string{"a.txt": "a1\n"})
		b, s := open(t, Copy, src)
		sub := filepath.Join(s.Dir, "sub")
		commitIn(t, sub, map[string]string{".gitignore": "*.local\n", "visible.txt": "v\n"})
		fixture(t, sub, map[string]string{"tracked.local": "t\n"})
		gitDo(t, sub, "add", "-f", "tracked.local")
		gitDo(t, sub, "commit", "-q", "-m", "track local")
		return b, s, filepath.Join(sub, ".git")
	}

	t.Run("directory", func(t *testing.T) {
		b, s, subGit := setupSub(t)
		if err := os.Mkdir(filepath.Join(subGit, "sharedindex.bogus"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := b.Checkpoint(s, "t1"); err != nil {
			t.Fatalf("Checkpoint: %v", err)
		}
		want := []string{"sub/.gitignore", "sub/tracked.local", "sub/visible.txt"}
		if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, want) {
			t.Fatalf("changeset: %v, want %v", got, want)
		}
	})

	t.Run("symlink out", func(t *testing.T) {
		b, s, subGit := setupSub(t)
		outside := filepath.Join(t.TempDir(), "secret")
		if err := os.WriteFile(outside, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(subGit, "sharedindex.bogus")); err != nil {
			t.Fatal(err)
		}
		if _, err := b.Checkpoint(s, "t1"); err != nil {
			t.Fatalf("Checkpoint: %v", err)
		}
		want := []string{"sub/.gitignore", "sub/tracked.local", "sub/visible.txt"}
		if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, want) {
			t.Fatalf("changeset: %v, want %v", got, want)
		}
	})
}

func TestGitExcludesFileDotDotAfterSymlink(t *testing.T) {
	cases := []struct {
		name     string
		absAlias bool
		viaLink  bool
	}{
		{name: "relative alias"},
		{name: "absolute alias", absAlias: true},
		{name: "absolute symlink target with dotdot", viaLink: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := t.TempDir()
			commitIn(t, src, map[string]string{"a.txt": "a1\n"})
			b, s := open(t, Copy, src)
			sub := filepath.Join(s.Dir, "sub")
			if err := os.MkdirAll(filepath.Join(sub, "deep", "sub"), 0o755); err != nil {
				t.Fatal(err)
			}
			aliasTarget := filepath.Join("deep", "sub")
			if tc.absAlias {
				aliasTarget = filepath.Join(sub, "deep", "sub")
			}
			if err := os.Symlink(aliasTarget, filepath.Join(sub, "alias")); err != nil {
				t.Fatal(err)
			}
			exVal := "alias/../rules"
			if tc.viaLink {
				if err := os.Symlink(sub+"/alias/../rules", filepath.Join(sub, "exlink")); err != nil {
					t.Fatal(err)
				}
				exVal = "exlink"
			}
			fixture(t, s.Dir, map[string]string{
				"sub/.git/config":   "[core]\n\texcludesFile = " + exVal + "\n",
				"sub/deep/rules":    "from-deep.txt\n",
				"sub/rules":         "from-top.txt\n",
				"sub/visible.txt":   "v\n",
				"sub/from-deep.txt": "d\n",
				"sub/from-top.txt":  "t\n",
			})
			if _, err := b.Checkpoint(s, "t1"); err != nil {
				t.Fatalf("Checkpoint: %v", err)
			}
			want := []string{"sub/alias", "sub/deep/rules", "sub/from-top.txt", "sub/rules", "sub/visible.txt"}
			if tc.viaLink {
				want = []string{"sub/alias", "sub/deep/rules", "sub/exlink", "sub/from-top.txt", "sub/rules", "sub/visible.txt"}
			}
			if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, want) {
				t.Fatalf("changeset: %v, want %v", got, want)
			}
		})
	}
}

func TestGitRepoConfigReadErrorFailsCheckpoint(t *testing.T) {
	t.Run("config", func(t *testing.T) {
		asReader(t, func() {
			src := t.TempDir()
			commitIn(t, src, map[string]string{"a.txt": "a1\n"})
			b, s := open(t, Copy, src)
			fixture(t, s.Dir, map[string]string{
				"sub/.git/config": "[core]\n\texcludesFile = local-ex\n",
				"sub/local-ex":    "secret.txt\n",
				"sub/secret.txt":  "s\n",
				"sub/visible.txt": "v\n",
			})
			cfg := filepath.Join(s.Dir, "sub", ".git", "config")
			if err := os.Chmod(cfg, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(cfg, 0o644) })
			_, err := b.Checkpoint(s, "t1")
			if !errors.Is(err, fs.ErrPermission) {
				t.Fatalf("Checkpoint error = %v, want fs.ErrPermission", err)
			}
		})
	})

	t.Run("config.worktree", func(t *testing.T) {
		asReader(t, func() {
			src := t.TempDir()
			commitIn(t, src, map[string]string{"a.txt": "a1\n"})
			b, s := open(t, Copy, src)
			fixture(t, s.Dir, map[string]string{
				"sub/.git/config":          "[core]\n\trepositoryformatversion = 1\n[extensions]\n\tworktreeConfig = true\n",
				"sub/.git/config.worktree": "[core]\n\texcludesFile = local-wt\n",
				"sub/local-wt":             "secret.txt\n",
				"sub/secret.txt":           "s\n",
				"sub/visible.txt":          "v\n",
			})
			wt := filepath.Join(s.Dir, "sub", ".git", "config.worktree")
			if err := os.Chmod(wt, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(wt, 0o644) })
			_, err := b.Checkpoint(s, "t1")
			if !errors.Is(err, fs.ErrPermission) {
				t.Fatalf("Checkpoint error = %v, want fs.ErrPermission", err)
			}
		})
	})
}
