package folders

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A folder keeps its reference: the same path, cleaned, gives the same one,
// across a restart; the file is the owner's only; the path never shows in
// what List reports.
func TestRegistry(t *testing.T) {
	p := filepath.Join(t.TempDir(), "folders.json")
	r, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if !connectorShape(r.Machine()) {
		t.Fatalf("connector %q", r.Machine())
	}
	dir := t.TempDir()
	ref, err := r.Register(dir)
	if err != nil || !strings.HasPrefix(ref, "fld_") || len(ref) != 20 || ref != Ref(dir) {
		t.Fatalf("%q %v", ref, err)
	}
	if again, _ := r.Register(dir + "/."); again != ref {
		t.Fatalf("the cleaned path got %q, want %q", again, ref)
	}
	if _, err := r.Register("relative/path"); err == nil {
		t.Fatal("a relative path was kept")
	}
	if info, err := os.Stat(p); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("folders.json: %v %v", info.Mode(), err)
	}
	r2, err := Open(p)
	if err != nil || r2.Machine() != r.Machine() {
		t.Fatalf("reopened: %v", err)
	}
	if got, ok := r2.Path(ref); !ok || got != filepath.Clean(dir) {
		t.Fatalf("path %q %v", got, ok)
	}
	if _, ok := r2.Path("fld_0000000000000000"); ok {
		t.Fatal("an unknown reference resolved")
	}
	list := r2.List(10)
	if len(list) != 1 || list[0].Ref != ref || list[0].Name != filepath.Base(dir) {
		t.Fatalf("%+v", list)
	}
	if err := os.WriteFile(p, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(p); err == nil {
		t.Fatal("a broken file was read")
	}
}

// A folder in what an earlier release left of a copy is a folder as any other: listed
// while it is used, and left out, still registered, once it is not.
func TestListHoldsAFolderInAnOldCopy(t *testing.T) {
	home := t.TempDir()
	r, err := Open(filepath.Join(home, "folders.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	r.SetClock(func() time.Time { return now })
	old := []string{filepath.Join(home, "work", "copies", "ws_0123456789abcdef"), "/old/home/worktrees/job_2f2e608012a9ca19/sub"}
	for _, f := range old {
		if _, err := r.Register(f); err != nil {
			t.Fatal(err)
		}
	}
	listed := func() (out []string) {
		for _, f := range r.List(100) {
			path, _ := r.Path(f.Ref)
			out = append(out, path)
		}
		slices.Sort(out)
		return out
	}
	slices.Sort(old)
	if got := listed(); !slices.Equal(got, old) {
		t.Errorf("listed %q, want %q", got, old)
	}
	now = now.Add(IdleAfter)
	if got := listed(); len(got) != 0 {
		t.Errorf("not used for %s, and listed: %q", IdleAfter, got)
	}
	if got, err := r.Paths(); err != nil || !slices.Equal(got, old) {
		t.Errorf("registered %q %v, want %q", got, err, old)
	}
}

// A typed folder must be an existing directory this user can read; each
// refusal is its own sentence, and Add registers only a folder that passes.
func TestAddChecks(t *testing.T) {
	r, err := Open(filepath.Join(t.TempDir(), "folders.json"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o700) })
	cases := []struct {
		path string
		want error
	}{
		{"relative", ErrNotAbsolute},
		{filepath.Join(dir, "nope"), ErrNoFolder},
		{file, ErrNotDir},
		{locked, ErrUnreadable},
		{dir, nil},
	}
	for _, c := range cases {
		if c.want == ErrUnreadable && os.Geteuid() == 0 {
			continue // root reads every folder
		}
		ref, err := r.Add(c.path)
		if err != c.want {
			t.Errorf("Add(%s): %v, want %v", c.path, err, c.want)
		}
		if _, ok := r.Path(Ref(c.path)); ok != (c.want == nil) || (c.want == nil && ref != Ref(dir)) {
			t.Errorf("Add(%s) registered %v, ref %q", c.path, ok, ref)
		}
	}
}

// Expand reads a leading ~ or ~/ as the given home and leaves every other
// path for CheckShape; with no home, a ~ path is refused in plain words.
func TestExpand(t *testing.T) {
	home := filepath.Join(t.TempDir(), "u")
	cases := []struct {
		path, home, want string
		err              error
	}{
		{"~", home, home, nil},
		{"~/", home, home, nil},
		{"~/Sites/project", home, filepath.Join(home, "Sites", "project"), nil},
		{"/abs/path", home, "/abs/path", nil},
		{"relative", home, "relative", nil},
		{"~root/x", home, "~root/x", nil},
		{"~/x", "", "", ErrNoHome},
	}
	for _, c := range cases {
		got, err := Expand(c.path, c.home)
		if got != c.want || err != c.err {
			t.Errorf("Expand(%q, %q) = %q, %v; want %q, %v", c.path, c.home, got, err, c.want, c.err)
		}
	}
	// What Expand leaves relative, CheckShape refuses.
	for _, p := range []string{"relative", "~root/x"} {
		got, _ := Expand(p, home)
		if CheckShape(got) != ErrNotAbsolute {
			t.Errorf("CheckShape(Expand(%q)) accepted a relative path", p)
		}
	}
}

// agentbus up and its runner, two processes, open one folders.json: each sees
// what the other registered, and neither write drops the other's folders.
func TestRegistrySharedByTwo(t *testing.T) {
	p := filepath.Join(t.TempDir(), "folders.json")
	a, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if a.Machine() != b.Machine() {
		t.Fatalf("two machine ids: %s %s", a.Machine(), b.Machine())
	}
	one, err := a.Register("/work/one")
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := b.Path(one); !ok || got != "/work/one" {
		t.Fatalf("the other process sees %q %v", got, ok)
	}
	two, err := b.Register("/work/two")
	if err != nil {
		t.Fatal(err)
	}
	three, err := a.Register("/work/three")
	if err != nil {
		t.Fatal(err)
	}
	c, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{one, two, three} {
		if _, ok := c.Path(ref); !ok {
			t.Fatalf("%s lost from the file", ref)
		}
	}
}

// Paths fails while the file another process changed cannot be read, so no
// wall is built from a list that misses a folder, and reads it again once it
// can: a failed read does not mark the change seen (found in review
// 2026-11-28).
func TestPathsFailsOnAnUnreadableFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "folders.json")
	a, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	one, two := t.TempDir(), t.TempDir()
	if _, err := a.Register(one); err != nil {
		t.Fatal(err)
	}
	if got, err := b.Paths(); err != nil || len(got) != 1 {
		t.Fatalf("paths: %q %v", got, err)
	}
	if _, err := a.Register(two); err != nil {
		t.Fatal(err)
	}
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := b.Paths(); err == nil {
		t.Fatalf("an unreadable list gave %q", got)
	}
	// The same bytes back, at the same size: the stamp may match the
	// unreadable one's, and the read must still happen.
	if err := os.WriteFile(path, good, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := b.Paths()
	if err != nil || len(got) != 2 {
		t.Fatalf("after the file was readable again: %q %v, want both folders", got, err)
	}
}

func TestListKeepsWholeCharacters(t *testing.T) {
	prefix := strings.Repeat("a", MaxName-1)
	for _, tc := range []struct{ name, want string }{
		{prefix + "猫", prefix},
		{prefix + "bc", prefix + "b"},
		{strings.Repeat("猫", 85), strings.Repeat("猫", 85)},
	} {
		r, err := Open(filepath.Join(t.TempDir(), "folders.json"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.Register(filepath.Join("/work", tc.name)); err != nil {
			t.Fatal(err)
		}
		if list := r.List(1); len(list) != 1 || list[0].Name != tc.want {
			t.Errorf("List gave %+v, want one folder named %q", list, tc.want)
		}
	}
}
