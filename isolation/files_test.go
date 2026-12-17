package isolation

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSessionFilesOutsideCopyAndRemovedOnClose(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wd := t.TempDir()
	b := copyBackend{}
	s, err := b.Open(Request{ID: "ws_files0000000001", Workdir: wd, Folder: src})
	if err != nil {
		t.Fatal(err)
	}
	// Place a file in the session's files folder beside the copy.
	dir := SessionFilesDir(wd, s.ID, "ses_1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	img := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(img, []byte("pngdata"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Checkpoint and Diff must see zero workspace changes from session files.
	cp, err := b.Checkpoint(s, "t1")
	if err != nil {
		t.Fatal(err)
	}
	diff, err := b.Diff(s, Base, cp.Name)
	if err != nil {
		t.Fatal(err)
	}
	if len(diff.Files) != 0 {
		t.Fatalf("diff saw uploaded session file: %+v", diff.Files)
	}
	// Close removes FilesDir along with the copy.
	if err := b.Close(s); err != nil {
		t.Fatal(err)
	}
	if exists(FilesDir(wd, s.ID)) {
		t.Fatalf("FilesDir still exists after Close: %s", FilesDir(wd, s.ID))
	}
}

func TestRemoveLeftCleansSessionFiles(t *testing.T) {
	t.Parallel()
	wd := t.TempDir()
	ws := "ws_files0000000002"
	dir := SessionFilesDir(wd, ws, "ses_pre")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "shot.png"), []byte("png"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RemoveLeft(wd, ws); err != nil {
		t.Fatal(err)
	}
	if exists(FilesDir(wd, ws)) {
		t.Fatalf("FilesDir still exists after RemoveLeft: %s", FilesDir(wd, ws))
	}
}
