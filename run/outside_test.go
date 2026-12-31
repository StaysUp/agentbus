package run

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/staysup/agentbus/harness"
)

// marksFor is a turn of the harness named in root/work, with its own temp folder
// and HOME beside it, and no far mount.
func marksFor(t *testing.T, name string) (f *turnFiles, root string) {
	t.Helper()
	root = t.TempDir()
	for _, d := range []string{"work/sub", "out", "temp", "home", "work2"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	h, _ := harness.Get(name)
	f = newTurnFiles(h.Info().FileTools, filepath.Join(root, "work"), filepath.Join(root, "temp"), filepath.Join(root, "home"), "")
	if f == nil {
		t.Fatal("no marks for the turn")
	}
	f.mounts = func() ([]string, error) { return nil, nil }
	return f, root
}

func link(t *testing.T, to, at string) {
	t.Helper()
	if err := os.Symlink(to, at); err != nil {
		t.Fatal(err)
	}
}

func TestOutsideTheTurnsFolders(t *testing.T) {
	f, root := marksFor(t, "opencode")
	in := func(p string) string { return filepath.Join(root, p) }
	link(t, in("out"), in("work/away"))        // a link out
	link(t, in("work"), in("out/back"))        // a link in
	link(t, "../out/new.txt", in("work/leaf")) // a file's link to one not there yet
	link(t, "circle", in("work/circle"))
	link(t, in("work"), in("home/work"))
	for _, c := range []struct {
		name, path string
		want       bool
	}{
		{"a file in the folder", in("work/a.txt"), false},
		{"one not there yet, nor its folders", in("work/x/y/a.txt"), false},
		{"the folder itself", in("work"), false},
		{"beside it", in("out/a.txt"), true},
		{"beside it, not there yet", in("nowhere/x/a.txt"), true},
		{"a folder whose name starts the same", in("work2/a.txt"), true},
		{"the turn's temp folder", in("temp/a.txt"), false},
		{"the turn's HOME", in("home/notes.md"), true},
		{"relative", "a.txt", false},
		{"relative, up and back", "../work/a.txt", false},
		{"relative, up", "../out/a.txt", true},
		{".. in the middle", in("work/sub/../../out/a.txt"), true},
		{".. that stays", in("work/sub/../a.txt"), false},
		{"~", "~/a.txt", true},
		{"~ through a link in", "~/work/a.txt", false},
		{"through a link out", "away/a.txt", true},
		{"through a link in", in("out/back/a.txt"), false},
		{"a file's own link out", "leaf", true},
		{"a circle of links says nothing", "circle/a.txt", false},
		{"another user's ~ says nothing", "~root/a.txt", false},
		{"no path says nothing", "", false},
		{"a NUL says nothing", in("out/a\x00.txt"), false},
		{"one too long says nothing", in("out/" + strings.Repeat("a/", maxPathLen)), false},
	} {
		if got := f.outside([]string{c.path}, true); got != c.want {
			t.Errorf("%s: outside(%q) = %v, want %v", c.name, c.path, got, c.want)
		}
	}
	if !f.outside([]string{"a.txt", "~root/x", in("out/a.txt")}, true) {
		t.Error("one path of several is outside, and the call is not marked")
	}
	if f.outside([]string{"a.txt", in("temp/b")}, true) {
		t.Error("every path is inside, and the call is marked")
	}
	if f.outside([]string{"../out/a.txt"}, false) {
		t.Error("a side call's relative path was read from the turn's folder")
	}
	if !f.outside([]string{in("out/a.txt")}, false) {
		t.Error("a side call's absolute path outside is not marked")
	}
}

// Each harness reads a path its own way (harness.FileTools).
func TestOutsideAsEachHarnessReadsAPath(t *testing.T) {
	for _, c := range []struct {
		harness, path string
		want          bool
	}{
		{"codex", "~/a.txt", false}, // a folder named ~
		{"codex", "../out/a.txt", true},
		{"claude", "~/a.txt", true},
		{"claude", "../out/a.txt", false}, // from wherever its shell is: not read
	} {
		f, _ := marksFor(t, c.harness)
		if got := f.outside([]string{c.path}, true); got != c.want {
			t.Errorf("%s: outside(%q) = %v, want %v", c.harness, c.path, got, c.want)
		}
	}
	f, root := marksFor(t, "agy")
	for p, want := range map[string]bool{
		"file://" + root + "/out/a%20b.txt": true, "file://" + root + "/work/a.txt": false,
		"file://elsewhere" + root + "/out/a.txt": false, // another machine's: not read
		"../out/a.txt":                           false, // agy refuses it
	} {
		if got := f.outside([]string{p}, true); got != want {
			t.Errorf("agy: outside(%q) = %v, want %v", p, got, want)
		}
	}
}

// Another case of the folder's name is the folder where the disk says so.
func TestOutsideAsksTheDiskAboutCase(t *testing.T) {
	f, root := marksFor(t, "opencode")
	other := filepath.Join(root, "WORK")
	_, err := os.Stat(other)
	if got, want := f.outside([]string{other + "/new.txt"}, true), err != nil; got != want {
		t.Errorf("outside(WORK/new.txt) = %v, want %v on this disk", got, want)
	}
	if runtime.GOOS == "darwin" && err != nil {
		t.Log("this disk tells case apart, so the other half is not shown")
	}
}

// A walk never asks a far mount anything, nor looks into another user's folder.
// A folder of the turn's own on such a mount is read as any other.
func TestOutsideLooksIntoNoFarMountNorAnothersFolder(t *testing.T) {
	f, root := marksFor(t, "opencode")
	real := f.real[0][:len(f.real[0])-len("/work")]
	link(t, filepath.Join(root, "work"), filepath.Join(root, "out/back"))
	back := []string{filepath.Join(root, "out/back/a.txt")}
	if f.outside(back, true) {
		t.Fatal("the link in was not followed")
	}
	f.mounts = func() ([]string, error) { return []string{real + "/out"}, nil }
	if !f.outside(back, true) {
		t.Error("the walk read a link on a far mount")
	}
	f.mounts = func() ([]string, error) { return []string{real}, nil }
	if f.outside([]string{"a.txt"}, true) || !f.outside([]string{"../out/a.txt"}, true) {
		t.Error("a turn whose own folder is on a far mount is not read")
	}
	f.mounts = func() ([]string, error) { return nil, errors.New("unknown") }
	if f.outside([]string{"../out/a.txt"}, true) {
		t.Error("a call was marked with the mounts unknown")
	}
	// Every folder here is the test's own: with another uid for the runner,
	// out is another user's. The folders above the turn's are still walked.
	f.mounts = func() ([]string, error) { return nil, nil }
	f.uid, f.system = f.uid+1, f.uid+2
	if !f.outside(back, true) {
		t.Error("the walk looked into another user's folder")
	}
	if f.outside([]string{"a.txt"}, true) {
		t.Error("the turn's own folder, below another user's, is not found")
	}
}

// A pipe is only named, never opened: opening one waits for its other end. One in
// the folder and one outside, each by itself, and a path below each.
func TestOutsideOpensNothing(t *testing.T) {
	f, root := marksFor(t, "opencode")
	for dir, want := range map[string]bool{"work": false, "out": true} {
		p := filepath.Join(root, dir, "pipe")
		if err := syscall.Mkfifo(p, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{p, p + "/x"} {
			if got := f.outside([]string{path}, true); got != want {
				t.Errorf("outside(%s) = %v, want %v", path, got, want)
			}
		}
	}
}

// This machine's own list of mounts reads, and / is not among the far ones.
func TestFarMountsReads(t *testing.T) {
	far, err := farMounts()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range far {
		if !filepath.IsAbs(m) || m == "/" {
			t.Errorf("far mount %q", m)
		}
	}
}

func TestFileCallsGoWithTheTurn(t *testing.T) {
	e := &Engine{}
	f, root := marksFor(t, "codex")
	e.replaced.setFiles("s1", "t_1", f)
	if c := e.FileCalls("s1", "t_1"); len(c.Tools.Tools) == 0 || !c.Outside([]string{root + "/out/a"}, true) {
		t.Error("a running turn has no file calls")
	}
	if c := e.FileCalls("s1", "t_2"); c.Outside != nil {
		t.Error("another turn has them")
	}
	e.replaced.clear("s1", "t_1")
	if c := e.FileCalls("s1", "t_1"); c.Outside != nil {
		t.Error("an ended turn has them")
	}
}
