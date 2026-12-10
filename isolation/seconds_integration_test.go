//go:build integration

package isolation

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/connector"
	"github.com/staysup/agentbus/workspace"
)

// secondsOnly makes the copy's disk keep file times to the second only, as
// a Mac folder shared into Docker, a network share or FAT do, for t.
func secondsOnly(t *testing.T) {
	t.Helper()
	setTimes = func(p string, a, m time.Time) error {
		return os.Chtimes(p, a.Truncate(time.Second), m.Truncate(time.Second))
	}
	t.Cleanup(func() { setTimes = os.Chtimes })
}

// A copy on a disk that keeps times to the second only holds no file with
// the folder's time, so the time cannot show that the person's file is as
// the Base saw it; nor can it for a file whose change time is recent, as
// every file here is. Its content still can: a changed file applies, a big
// one whose size changed and a big one removed included, and a file the
// person changed meanwhile is still refused, with nothing written. Before,
// every changed file the Base left unhashed was refused as changed in the
// folder (#130).
//
// The Base hashes are learned by a checkpoint's learnBase, which only the
// overlay copy runs: a folder Copy checkpoints through its git shadow.
func TestApplyWhereTheCopyKeepsSecondsOnly(t *testing.T) {
	if why := OverlayWhy(t.TempDir()); why != "" {
		t.Skipf("needs an overlay copy, the one that learns Base hashes (a Copy checkpoints through git): %s", why)
	}
	secondsOnly(t)
	src := t.TempDir()
	fixture(t, src, map[string]string{"a.txt": "a1\n", "b.txt": "b1\n", "big.bin": strings.Repeat("x", MaxFileDiff+10),
		"gone.bin": strings.Repeat("g", MaxFileDiff+10)})
	changed := []string{"a.txt", "big.bin", "gone.bin"}
	// An hour ago, and never on a whole second, so the Base records these
	// files by their times only.
	old := time.Now().Add(-time.Hour).Truncate(time.Second).Add(123456789)
	want := map[string]string{}
	for _, p := range []string{"a.txt", "b.txt", "big.bin", "gone.bin"} {
		if err := os.Chtimes(filepath.Join(src, p), old, old); err != nil {
			t.Fatal(err)
		}
		h, _, err := workspace.HashOf(filepath.Join(src, p))
		if err != nil {
			t.Fatal(err)
		}
		want[p] = h
	}
	b, s := open(t, Overlay, src)
	base := baseFiles(t, s)
	for _, p := range changed {
		if f, ok := base.File(p); !ok || f.Hash != "" {
			t.Fatalf("the Base should hold %s unhashed, so the turn's checkpoint must learn it: %+v", p, f)
		}
	}
	fixture(t, s.Dir, map[string]string{"a.txt": "a2\n", "big.bin": strings.Repeat("y", MaxFileDiff+20)})
	os.Remove(filepath.Join(s.Dir, "gone.bin"))
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	learned := readLearned(s)
	for _, p := range changed {
		if got := learned[p].Hash; got != want[p] {
			t.Fatalf("the checkpoint learned %s's Base hash as %q, want %q", p, got, want[p])
		}
	}
	if _, err := applyIn(t, s, src, Base, "t1"); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if read(t, filepath.Join(src, "a.txt")) != "a2\n" || read(t, filepath.Join(src, "big.bin")) != strings.Repeat("y", MaxFileDiff+20) ||
		read(t, filepath.Join(src, "gone.bin")) != "<missing>" {
		t.Fatal("not applied")
	}

	// A real conflict: the person edits b.txt, which the next turn changes
	// too; a.txt the turn changes again.
	_, s2 := open(t, Overlay, src)
	fixture(t, s2.Dir, map[string]string{"a.txt": "a3\n", "b.txt": "b2\n"})
	if _, err := b.Checkpoint(s2, "t1"); err != nil {
		t.Fatal(err)
	}
	fixture(t, src, map[string]string{"b.txt": "mine\n"})
	var c *connector.Conflict
	if _, err := applyIn(t, s2, src, Base, "t1"); !errors.As(err, &c) || len(c.Files) != 1 || c.Files[0].Path != "b.txt" || c.Files[0].Why != connector.WhyChanged {
		t.Fatalf("want b.txt refused as changed, got %v", err)
	}
	if read(t, filepath.Join(src, "a.txt")) != "a2\n" || read(t, filepath.Join(src, "b.txt")) != "mine\n" {
		t.Fatal("a refused apply wrote a file")
	}
}

// baseFiles is s's Base as recorded, before any hash is learned for it.
func baseFiles(t *testing.T, s *Space) *workspace.Snapshot {
	t.Helper()
	list, err := headers(s)
	if err != nil {
		t.Fatal(err)
	}
	h, ok := find(list, Base)
	if !ok {
		t.Fatal("no Base checkpoint")
	}
	tr := s.trees()
	one := []header{h}
	if err := migrate(s, tr, one); err != nil {
		t.Fatal(err)
	}
	snap, err := tr.flatten(one[0].Tree.Root)
	if err != nil {
		t.Fatal(err)
	}
	return snap
}
