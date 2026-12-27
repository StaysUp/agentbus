package isolation

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A repo a turn makes in its copy is read for which files are the work, and
// only inside the copy: a .git file's gitdir, a commondir, or a
// core.excludesFile it writes is never followed to a place outside the
// copy, so no rule read from outside decides what the copy records. Each
// case below names, outside the copy, a rule that would leave out sub/x.txt:
// read, it would drop the file from the checkpoint.
func TestCopyGitNeverFollowsAPointerOut(t *testing.T) {
	// outsideGit is a git folder outside the copy whose info/exclude leaves
	// out x.txt.
	outsideGit := func(t *testing.T) string {
		d := filepath.Join(t.TempDir(), "elsewhere.git")
		fixture(t, d, map[string]string{"info/exclude": "x.txt\n"})
		return d
	}
	cases := map[string]func(t *testing.T, sub string){
		"a gitdir to an absolute path": func(t *testing.T, sub string) {
			fixture(t, sub, map[string]string{".git": "gitdir: " + outsideGit(t) + "\n"})
		},
		"a gitdir that climbs out": func(t *testing.T, sub string) {
			rel, err := filepath.Rel(sub, outsideGit(t))
			if err != nil {
				t.Fatal(err)
			}
			fixture(t, sub, map[string]string{".git": "gitdir: " + rel + "\n"})
		},
		"a commondir out": func(t *testing.T, sub string) {
			fixture(t, sub, map[string]string{".git/HEAD": "ref: refs/heads/main\n", ".git/commondir": outsideGit(t) + "\n"})
		},
		"a core.excludesFile out": func(t *testing.T, sub string) {
			rules := filepath.Join(t.TempDir(), "rules")
			if err := os.WriteFile(rules, []byte("x.txt\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			fixture(t, sub, map[string]string{
				".git/HEAD":   "ref: refs/heads/main\n",
				".git/config": "[core]\n\texcludesFile = " + rules + "\n",
			})
		},
	}
	for name, make := range cases {
		t.Run(name, func(t *testing.T) {
			src := t.TempDir()
			fixture(t, src, map[string]string{"a.txt": "a"})
			b, s := open(t, Copy, src)
			sub := filepath.Join(s.Dir, "sub")
			fixture(t, sub, map[string]string{"x.txt": "x", "y.txt": "y"})
			make(t, sub)
			if _, err := b.Checkpoint(s, "t1"); err != nil {
				t.Fatal(err)
			}
			got := changesetNames(t, s, "t1")
			if !slices.Contains(got, "sub/y.txt") {
				t.Fatalf("changeset %v lacks sub/y.txt", got)
			}
			if !slices.Contains(got, "sub/x.txt") {
				t.Fatalf("changeset %v lacks sub/x.txt: a rule outside the copy was read", got)
			}
		})
	}
}

// A fork made from a copy keeps the rules of the repos a turn made there, as
// a copy keeps the person's; a .git file's gitdir is followed only inside the
// fork's own files, so no rule from outside the copy comes with it.
func TestForkNeverFollowsAPointerOut(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "a"})
	b, s := open(t, Copy, src)
	outside := filepath.Join(t.TempDir(), "elsewhere.git")
	fixture(t, outside, map[string]string{"info/exclude": "x.txt\n"})
	fixture(t, s.Dir, map[string]string{"sub/x.txt": "x", "sub/.git": "gitdir: " + outside + "\n"})
	cp, err := b.Checkpoint(s, "t1")
	if err != nil {
		t.Fatal(err)
	}
	fork, err := b.Open(Request{ID: "job_2", Workdir: s.Workdir, From: s, FromCheckpoint: cp.Name})
	if err != nil {
		t.Fatalf("fork: %v", err)
	}
	t.Cleanup(func() { b.Close(fork) })
	fixture(t, fork.Dir, map[string]string{"sub/x.txt": "x2"})
	c, err := b.Checkpoint(fork, "f1")
	if err != nil {
		t.Fatal(err)
	}
	if c.Name != "f1" {
		t.Fatal("the fork recorded no change to sub/x.txt: a rule outside the copy came with the fork")
	}
	if got := changesetNames(t, fork, "f1"); !slices.Contains(got, "sub/x.txt") {
		t.Fatalf("the fork's changeset %v lacks sub/x.txt: a rule outside the copy came with the fork", got)
	}
}

// A fork builds its top's repo from the .git the copy holds there, which a
// turn may have written: only a git folder all inside it is read, so no
// gitdir or commondir it names brings another repo's objects into the fork.
func TestForkTopNeverFollowsAPointerOut(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret")
	fixture(t, outside, map[string]string{"s.txt": swapSecret})
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=x", "-c", "user.email=x@x", "commit", "-q", "-m", "s"}} {
		if out, err := exec.Command("git", append([]string{"-C", outside}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	cases := map[string]map[string]string{
		"a .git file":         {".git": "gitdir: " + filepath.Join(outside, ".git") + "\n"},
		"a commondir":         {".git/HEAD": "ref: refs/heads/main\n", ".git/commondir": filepath.Join(outside, ".git") + "\n"},
		"a core.excludesFile": nil,
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			src := t.TempDir()
			fixture(t, src, map[string]string{"a.txt": "a"})
			b, s := open(t, Copy, src)
			if files == nil {
				// A repo the turn made, whose config names a file outside.
				for _, args := range [][]string{{"init", "-q"}, {"config", "core.excludesFile", filepath.Join(outside, "s.txt")}} {
					if out, err := exec.Command("git", append([]string{"-C", s.Dir}, args...)...).CombinedOutput(); err != nil {
						t.Fatalf("git %v: %v %s", args, err, out)
					}
				}
			}
			fixture(t, s.Dir, files)
			cp, err := b.Checkpoint(s, "t1")
			if err != nil {
				t.Fatal(err)
			}
			fork, err := b.Open(Request{ID: "job_2", Workdir: s.Workdir, From: s, FromCheckpoint: cp.Name})
			if err != nil {
				t.Fatalf("fork: %v", err)
			}
			t.Cleanup(func() { b.Close(fork) })
			gd := filepath.Join(fork.Dir, ".git")
			if _, err := os.Stat(gd); err != nil {
				return // no repo at the fork's top: nothing came in
			}
			out, _ := exec.Command("git", "--git-dir="+gd, "cat-file", "--batch-all-objects", "--batch").Output()
			if strings.Contains(string(out), swapSecret) {
				t.Error("the fork's repo holds another repo's objects, named by a pointer a turn wrote")
			}
			noSecretUnder(t, "the fork", fork.Dir)
		})
	}
}

// A fork of a copy of several folders, where a turn made one folder a link
// to another repo outside: the fork's top is looked up in the copy only, so
// that repo's .git is never moved or removed.
func TestForkTopLinkedOutIsNotTouched(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "wt")
	fixture(t, outside, map[string]string{"o.txt": "o", ".git": "gitdir: /nowhere\n"})
	one, two := t.TempDir(), t.TempDir()
	fixture(t, one, map[string]string{"a.txt": "a"})
	fixture(t, two, map[string]string{"b.txt": "b"})
	b, s := openPlacesT(t, []Place{{Name: "one", Folder: one, Ref: "fld_1"}, {Name: "two", Folder: two, Ref: "fld_2"}})
	if err := os.RemoveAll(filepath.Join(s.Root, "two")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(s.Root, "two")); err != nil {
		t.Fatal(err)
	}
	cp, err := b.Checkpoint(s, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if fork, err := b.Open(Request{ID: "job_2", Workdir: s.Workdir, From: s, FromCheckpoint: cp.Name}); err == nil {
		t.Cleanup(func() { b.Close(fork) })
	}
	if got, err := os.ReadFile(filepath.Join(outside, ".git")); err != nil || string(got) != "gitdir: /nowhere\n" {
		t.Fatalf("the outside repo's .git changed: %q %v", got, err)
	}
}

// A fork builds its top's repo from a config a turn wrote: an [include] it
// names outside the copy is never read.
func TestForkTopNeverReadsAnInclude(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "inc")
	fixture(t, outside, map[string]string{"cfg": "[user]\n\tname = " + swapSecret + "\n"})
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "a"})
	b, s := open(t, Copy, src)
	for _, args := range [][]string{{"init", "-q"}, {"config", "include.path", filepath.Join(outside, "cfg")}} {
		if out, err := exec.Command("git", append([]string{"-C", s.Dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	cp, err := b.Checkpoint(s, "t1")
	if err != nil {
		t.Fatal(err)
	}
	fork, err := b.Open(Request{ID: "job_2", Workdir: s.Workdir, From: s, FromCheckpoint: cp.Name})
	if err != nil {
		t.Fatalf("fork: %v", err)
	}
	t.Cleanup(func() { b.Close(fork) })
	got, err := os.ReadFile(filepath.Join(fork.Dir, ".git", "config"))
	if err != nil {
		t.Fatalf("the fork has no repo of its own: %v", err)
	}
	if strings.Contains(string(got), swapSecret) {
		t.Fatal("the fork's config holds a value from a file a turn's config included")
	}
	noSecretUnder(t, "the fork", fork.Dir)
}
