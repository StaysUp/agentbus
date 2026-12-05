//go:build integration

package isolation

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// Which of a turn's files are its work is one decision, whichever backend
// holds the copy: the repo that owns each path says (gitwork.go). Each row
// runs on every backend this machine has (fast) and must leave the same
// changes in Review, and in the changeset an Apply reads. The copy backend is
// the reference, since it asked git first.

// forceAdd commits files past the folder's ignore rules (git add -f).
func forceAdd(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	fixture(t, dir, files)
	args := []string{"add", "-f"}
	for p := range files {
		args = append(args, p)
	}
	gitDo(t, dir, args...)
	gitDo(t, dir, "commit", "-q", "-m", "forced")
}

// writes makes files in the copy, as a turn does.
func writes(files map[string]string) func(*testing.T, string) {
	return func(t *testing.T, dir string) { fixture(t, dir, files) }
}

// removes takes paths out of the copy, whole folders included.
func removes(paths ...string) func(*testing.T, string) {
	return func(t *testing.T, dir string) {
		for _, p := range paths {
			if err := os.RemoveAll(filepath.Join(dir, filepath.FromSlash(p))); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// moves renames a path of the copy, making the folders of its new place.
func moves(from, to string) func(*testing.T, string) {
	return func(t *testing.T, dir string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, filepath.FromSlash(to))), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(dir, filepath.FromSlash(from)), filepath.Join(dir, filepath.FromSlash(to))); err != nil {
			t.Fatal(err)
		}
	}
}

// countGit puts a git on PATH that counts each run, and answers the count.
func countGit(t *testing.T) func() int {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on PATH")
	}
	shim, log := t.TempDir(), filepath.Join(t.TempDir(), "runs")
	script := "#!/bin/sh\necho . >> '" + log + "'\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(shim, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	return func() int {
		b, _ := os.ReadFile(log)
		return strings.Count(string(b), "\n")
	}
}

// writesMany makes n files under node_modules, a thousand to a folder.
func writesMany(n int) func(*testing.T, string) {
	return func(t *testing.T, dir string) {
		for i := 0; i < n; i++ {
			d := filepath.Join(dir, "node_modules", fmt.Sprintf("p%03d", i/1000))
			if i%1000 == 0 {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(d, fmt.Sprintf("f%04d.js", i%1000)), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// brief is m as a line, its first twenty paths when it holds more.
func brief(m map[string]string) string {
	var paths []string
	for p, c := range m {
		paths = append(paths, p+":"+c)
	}
	sort.Strings(paths)
	if len(paths) > 20 {
		return fmt.Sprintf("%d paths, among them %v", len(paths), paths[:20])
	}
	return fmt.Sprint(paths)
}

// ruleRow is one folder and what its turns do in it.
type ruleRow struct {
	name string
	// home: files of the person's HOME (their global git config).
	home  map[string]string
	setup func(t *testing.T, dir string)
	// turns: each is followed by a checkpoint.
	turns []func(*testing.T, string)
	// want: the changes from Base to the last checkpoint, path to change.
	want map[string]string
	// gitRuns, when not 0: the most git processes Open and the checkpoints may
	// start, however many files the turn made.
	gitRuns int
}

// ruleRows are the rows of TestRepoRulesOnEveryBackend.
func ruleRows() []ruleRow {
	return []ruleRow{
		{
			name: "a tracked file under an ignored folder is the work, its untracked neighbours are not",
			setup: func(t *testing.T, d string) {
				commitIn(t, d, map[string]string{".gitignore": "dist/\n", "app.py": "v1\n"})
				forceAdd(t, d, map[string]string{"dist/index.js": "d1\n"})
				fixture(t, d, map[string]string{"dist/other.js": "o1\n"})
			},
			turns: []func(*testing.T, string){writes(map[string]string{
				"dist/index.js": "d2\n", "dist/new.js": "n\n", "dist/other.js": "o2\n"})},
			want: map[string]string{"dist/index.js": "modified"},
		},
		{
			name: "a tracked build folder is the work, new files in it too, and the other built-in folders stay out",
			setup: func(t *testing.T, d string) {
				commitIn(t, d, map[string]string{"app.py": "v1\n", "build/out.js": "o1\n"})
				fixture(t, d, map[string]string{"node_modules/pkg/i.js": "i1\n"})
			},
			turns: []func(*testing.T, string){writes(map[string]string{
				"build/out.js": "o2\n", "build/new.js": "n\n", "node_modules/pkg/i.js": "i2\n", "node_modules/new.js": "n\n"})},
			want: map[string]string{"build/out.js": "modified", "build/new.js": "added"},
		},
		{
			name: "an ignored file the turn removes",
			setup: func(t *testing.T, d string) {
				commitIn(t, d, map[string]string{".gitignore": "*.pyc\n", "old.txt": "o\n", "keep.txt": "k\n"})
				fixture(t, d, map[string]string{"x.pyc": "x\n", "sub/y.pyc": "y\n"})
			},
			turns: []func(*testing.T, string){removes("x.pyc", "sub/y.pyc", "old.txt")},
			want:  map[string]string{"old.txt": "deleted"},
		},
		{
			name: "ignored folders removed whole, a tracked file in one, and a tracked folder made again",
			setup: func(t *testing.T, d string) {
				commitIn(t, d, map[string]string{".gitignore": "node_modules/\ndist/\n", "src/a.go": "a\n", "src/b.go": "b\n"})
				forceAdd(t, d, map[string]string{"dist/index.js": "d1\n"})
				fixture(t, d, map[string]string{"node_modules/pkg/index.js": "i\n", "node_modules/pkg/two.js": "t\n", "dist/other.js": "o\n"})
			},
			turns: []func(*testing.T, string){
				removes("node_modules", "dist", "src"),
				writes(map[string]string{"src/c.go": "c\n"}),
			},
			want: map[string]string{"dist/index.js": "deleted", "src/a.go": "deleted", "src/b.go": "deleted", "src/c.go": "added"},
		},
		{
			name: "a .gitignore in a subfolder holds under that folder only",
			setup: func(t *testing.T, d string) {
				commitIn(t, d, map[string]string{"sub/.gitignore": "gen/\n", "sub/src.go": "s1\n", "app.py": "v1\n"})
			},
			turns: []func(*testing.T, string){writes(map[string]string{
				"sub/gen/x.go": "x\n", "sub/src.go": "s2\n", "gen/top.go": "t\n"})},
			want: map[string]string{"sub/src.go": "modified", "gen/top.go": "added"},
		},
		{
			name: "the repo's info/exclude",
			setup: func(t *testing.T, d string) {
				commitIn(t, d, map[string]string{"app.py": "v1\n"})
				fixture(t, d, map[string]string{".git/info/exclude": "local/\n"})
			},
			turns: []func(*testing.T, string){writes(map[string]string{
				"app.py": "v2\n", "local/a.txt": "a\n", "other/b.txt": "b\n"})},
			want: map[string]string{"app.py": "modified", "other/b.txt": "added"},
		},
		{
			name: "the person's own core.excludesFile",
			home: map[string]string{".gitconfig": "[core]\n\texcludesFile = ~/global-ignore\n", "global-ignore": "*.swp\n"},
			setup: func(t *testing.T, d string) {
				commitIn(t, d, map[string]string{"app.py": "v1\n"})
			},
			turns: []func(*testing.T, string){writes(map[string]string{"x.swp": "s\n", "deep/y.swp": "s\n", "y.go": "y\n"})},
			want:  map[string]string{"y.go": "added"},
		},
		{
			name: "a folder that is no repo gets the built-in list",
			setup: func(t *testing.T, d string) {
				fixture(t, d, map[string]string{"a.txt": "a1\n", "dist/index.js": "d1\n", "node_modules/pkg/i.js": "i1\n"})
			},
			turns: []func(*testing.T, string){writes(map[string]string{
				"a.txt": "a2\n", "src/new.go": "n\n", "dist/index.js": "d2\n", "dist/new.js": "n\n",
				"node_modules/y.js": "y\n", "node_modules/pkg/i.js": "i2\n"})},
			want: map[string]string{"a.txt": "modified", "src/new.go": "added"},
		},
		{
			name: "a repo the top ignores decides for itself, and one under an ignored folder is not reached",
			setup: func(t *testing.T, d string) {
				commitIn(t, d, map[string]string{".gitignore": "vendored/\nnode_modules/\n", "app.py": "v1\n"})
				commitIn(t, filepath.Join(d, "vendored"), map[string]string{"lib.go": "l1\n"})
				fixture(t, d, map[string]string{"node_modules/pkg/index.js": "i1\n"})
				pkg := filepath.Join(d, "node_modules", "pkg")
				gitDo(t, pkg, "init", "-q")
				gitDo(t, pkg, "add", "-A")
				gitDo(t, pkg, "commit", "-q", "-m", "pkg")
			},
			turns: []func(*testing.T, string){writes(map[string]string{
				"app.py": "v2\n", "vendored/lib.go": "l2\n", "vendored/new.go": "n\n",
				"node_modules/pkg/index.js": "i2\n", "node_modules/pkg/new.js": "n\n"})},
			want: map[string]string{"app.py": "modified", "vendored/lib.go": "modified", "vendored/new.go": "added"},
		},
		{
			name: "a nested repo under an ignored folder stays reached when the turn untracks the file that led there",
			setup: func(t *testing.T, d string) {
				commitIn(t, d, map[string]string{".gitignore": "parent/\n", "app.py": "v1\n"})
				forceAdd(t, d, map[string]string{"parent/anchor.txt": "a1\n"})
				commitIn(t, filepath.Join(d, "parent", "inner"), map[string]string{"old.txt": "o1\n"})
			},
			turns: []func(*testing.T, string){func(t *testing.T, d string) {
				gitDo(t, d, "rm", "--cached", "-q", "parent/anchor.txt")
				fixture(t, d, map[string]string{"parent/inner/new.txt": "n\n"})
			}},
			want: map[string]string{"parent/inner/new.txt": "added"},
		},
		{
			name: "a turn that edits .gitignore keeps what an earlier checkpoint recorded",
			setup: func(t *testing.T, d string) {
				commitIn(t, d, map[string]string{".gitignore": "*.tmp\n", "app.py": "v1\n"})
			},
			turns: []func(*testing.T, string){
				writes(map[string]string{"x.gen": "x1\n", "app.py": "v2\n"}),
				writes(map[string]string{".gitignore": "*.tmp\n*.gen\n", "x.gen": "x2\n", "y.gen": "y\n"}),
			},
			want: map[string]string{".gitignore": "modified", "app.py": "modified", "x.gen": "added"},
		},
		{
			name: "a file moved into an ignored folder, and one moved out of it",
			setup: func(t *testing.T, d string) {
				commitIn(t, d, map[string]string{".gitignore": "node_modules/\n", "app.py": "v1\n", "lib/keep.go": "k\n"})
				fixture(t, d, map[string]string{"node_modules/pkg/index.js": "i\n"})
			},
			turns: []func(*testing.T, string){
				moves("app.py", "node_modules/app.py"),
				moves("node_modules/pkg/index.js", "lib/index.js"),
			},
			want: map[string]string{"app.py": "deleted", "lib/index.js": "added"},
		},
		{
			name: "a link in an ignored folder, and one outside it",
			setup: func(t *testing.T, d string) {
				commitIn(t, d, map[string]string{".gitignore": "node_modules/\n", "app.py": "v1\n"})
			},
			turns: []func(*testing.T, string){func(t *testing.T, d string) {
				if err := os.MkdirAll(filepath.Join(d, "node_modules", ".bin"), 0o755); err != nil {
					t.Fatal(err)
				}
				for from, to := range map[string]string{"../pkg/cli.js": "node_modules/.bin/tool", "app.py": "lnk"} {
					if err := os.Symlink(from, filepath.Join(d, filepath.FromSlash(to))); err != nil {
						t.Fatal(err)
					}
				}
			}},
			want: map[string]string{"lnk": "added"},
		},
		{
			name: "twenty thousand ignored files cost no git process each",
			setup: func(t *testing.T, d string) {
				commitIn(t, d, map[string]string{".gitignore": "node_modules/\n", "app.py": "v1\n"})
			},
			turns:   []func(*testing.T, string){writesMany(20000), writes(map[string]string{"app.py": "v2\n"})},
			want:    map[string]string{"app.py": "modified"},
			gitRuns: 250,
		},
	}
}

// A file the rules leave out is in neither Review nor the changeset, and one
// they keep is, on every backend.
func TestRepoRulesOnEveryBackend(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git on PATH")
	}
	for _, row := range ruleRows() {
		for _, name := range fast(t) {
			t.Run(row.name+"/"+name, func(t *testing.T) {
				if row.home != nil {
					home := t.TempDir()
					t.Setenv("HOME", home)
					t.Setenv("XDG_CONFIG_HOME", "")
					fixture(t, home, row.home)
				}
				src := t.TempDir()
				row.setup(t, src)
				age(t, src)
				runs := func() int { return 0 }
				if row.gitRuns > 0 {
					runs = countGit(t)
				}
				b, s := open(t, name, src)
				last := ""
				for i, turn := range row.turns {
					turn(t, s.Dir)
					c, err := b.Checkpoint(s, fmt.Sprintf("t%d", i+1))
					if err != nil {
						t.Fatal(err)
					}
					last = c.Name
				}
				c, err := b.Diff(s, Base, last)
				if err != nil {
					t.Fatal(err)
				}
				got := map[string]string{}
				for _, f := range c.Files {
					got[f.Path] = f.Change
				}
				if !reflect.DeepEqual(got, row.want) {
					t.Errorf("Review shows %s, want %v", brief(got), row.want)
				}
				var names []string
				for p := range row.want {
					names = append(names, p)
				}
				sort.Strings(names)
				if sets := changesetNames(t, s, last); !reflect.DeepEqual(sets, names) {
					t.Errorf("the changeset Apply reads holds %d paths, want %v", len(sets), names)
				}
				if n := runs(); row.gitRuns > 0 && n > row.gitRuns {
					t.Errorf("%d git processes, want at most %d: git is asked per folder, never per file", n, row.gitRuns)
				}
			})
		}
	}
}

// A turn's build output is not its work, so Apply writes only the source
// edit and never meets the folder's own copy of an ignored file, which the
// person's tools rewrite while the turn runs.
func TestIgnoredOutputIsNotTheWorkOnAnyBackend(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git on PATH")
	}
	for _, name := range fast(t) {
		t.Run(name, func(t *testing.T) {
			src := t.TempDir()
			commitIn(t, src, map[string]string{".gitignore": "__pycache__/\n", "app.py": "v1\n"})
			fixture(t, src, map[string]string{"__pycache__/app.pyc": "old\n", "node_modules/pkg/index.js": "old\n"})
			age(t, src)
			b, s := open(t, name, src)

			fixture(t, s.Dir, map[string]string{
				"app.py":                    "v2\n",
				"__pycache__/app.pyc":       "agent\n",
				"node_modules/pkg/index.js": "agent\n",
				"node_modules/new/x.js":     "agent\n",
			})
			if _, err := b.Checkpoint(s, "t1"); err != nil {
				t.Fatal(err)
			}
			if got := changesetNames(t, s, "t1"); !reflect.DeepEqual(got, []string{"app.py"}) {
				t.Errorf("the changeset holds %v, want [app.py]", got)
			}

			fixture(t, src, map[string]string{"__pycache__/app.pyc": "person\n"})
			if _, err := applyIn(t, s, src, Base, "t1"); err != nil {
				t.Errorf("apply: %v", err)
			}
			if got := read(t, filepath.Join(src, "app.py")); got != "v2\n" {
				t.Errorf("app.py in the folder: %q, want the turn's v2", got)
			}
			if got := read(t, filepath.Join(src, "__pycache__", "app.pyc")); got != "person\n" {
				t.Errorf("the folder's own pyc: %q, want it left as it was", got)
			}
			if got := read(t, filepath.Join(src, "node_modules", "new", "x.js")); got != "<missing>" {
				t.Errorf("the apply wrote ignored output into the folder: %q", got)
			}
		})
	}
}
