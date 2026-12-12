//go:build integration

package isolation

import (
	"os"
	"path/filepath"
	"testing"
)

// Diff marks symbolic link transitions with kind/old_kind and their link
// targets so Review distinguishes a file replaced with a symlink from an
// opaque binary edit (#317).
func TestDiffShowsLinkKindAndTarget(t *testing.T) {
	src := t.TempDir()
	fixture(t, src, map[string]string{"config.json": "{}\n"})
	if err := os.Symlink("old-target", filepath.Join(src, "retarget")); err != nil {
		t.Fatal(err)
	}
	b, s := open(t, Copy, src)
	defer b.Close(s)
	if err := os.Remove(filepath.Join(s.Dir, "config.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../.aws/credentials", filepath.Join(s.Dir, "config.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(s.Dir, "retarget")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("new-target", filepath.Join(s.Dir, "retarget")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("added-target", filepath.Join(s.Dir, "added")); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Checkpoint(s, "t1"); err != nil {
		t.Fatal(err)
	}
	c, err := b.Diff(s, Base, "t1")
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]int{}
	for i, f := range c.Files {
		byPath[f.Path] = i
	}
	cfg := c.Files[byPath["config.json"]]
	if cfg.OldKind != "file" || cfg.Kind != "link" || cfg.LinkTarget != "../../.aws/credentials" || !cfg.DiffLeftOut {
		t.Fatalf("config.json change = %+v", cfg)
	}
	ret := c.Files[byPath["retarget"]]
	if ret.OldKind != "link" || ret.OldLinkTarget != "old-target" || ret.Kind != "link" || ret.LinkTarget != "new-target" {
		t.Fatalf("retarget change = %+v", ret)
	}
	add := c.Files[byPath["added"]]
	if add.OldKind != "" || add.Kind != "link" || add.LinkTarget != "added-target" {
		t.Fatalf("added change = %+v", add)
	}
}
