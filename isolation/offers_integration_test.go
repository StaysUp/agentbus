//go:build integration

package isolation

import (
	"os"
	"path/filepath"
	"testing"
)

// A new copy of a folder keeps a private git, which its update and discard
// work in, as copy says it offers (Offers). It starts git, so it runs in
// the gate only.
func TestCopyOffersWhatItsCopyKeeps(t *testing.T) {
	if o := (copyBackend{}).Offers(); !o.Update || !o.Discard {
		t.Fatalf("copy offers %+v", o)
	}
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b, _ := Get(Copy)
	s, err := b.Open(Request{ID: "job_1", Workdir: filepath.Join(t.TempDir(), "worktrees"), Folder: folder})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close(s)
	if !s.hasShadow() {
		t.Fatal("a new copy of a folder keeps no private git, though copy says it offers Update and Discard")
	}

}
