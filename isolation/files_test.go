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

func TestRemoveSessionFilesByWorkspaceAndSession(t *testing.T) {
	t.Parallel()
	wd := t.TempDir()
	// Workspace-id match (.files/<ws>/...).
	ws1 := "ws_direct00000001"
	dir1 := SessionFilesDir(wd, ws1, "ses_a")
	if err := os.MkdirAll(dir1, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir1, "a.png"), []byte("png"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Session-id match inside another workspace (.files/<ws2>/<ses_b>).
	ws2 := "ws_direct00000002"
	dir2b := SessionFilesDir(wd, ws2, "ses_b")
	dir2c := SessionFilesDir(wd, ws2, "ses_c")
	for _, d := range []string{dir2b, dir2c} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "img.png"), []byte("png"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Reject path traversal ids.
	if err := RemoveSessionFiles(wd, "../escape"); err != ErrOutside {
		t.Fatalf("expected ErrOutside for traversal id, got %v", err)
	}
	// Removing by workspace id clears ws1 and leaves ws2 intact.
	if err := RemoveSessionFiles(wd, ws1); err != nil {
		t.Fatal(err)
	}
	if exists(FilesDir(wd, ws1)) {
		t.Fatalf("ws1 files dir still exists after RemoveSessionFiles")
	}
	if !exists(dir2b) || !exists(dir2c) {
		t.Fatalf("unrelated ws2 session dirs were removed")
	}
	// Removing by session id clears ses_b only, keeping ses_c.
	if err := RemoveSessionFiles(wd, "ses_b"); err != nil {
		t.Fatal(err)
	}
	if exists(dir2b) {
		t.Fatalf("ses_b still exists after RemoveSessionFiles")
	}
	if !exists(dir2c) {
		t.Fatalf("ses_c was removed when deleting ses_b")
	}
	// Removing the last session prunes empty ws2 and .files dirs.
	if err := RemoveSessionFiles(wd, "ses_c"); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(wd, filesFolder)) {
		t.Fatalf(".files dir should be pruned when empty")
	}
	// Symlinked .files is refused, never followed outside workdir.
	outside := t.TempDir()
	outsideSub := filepath.Join(outside, ws1)
	if err := os.MkdirAll(outsideSub, 0o700); err != nil {
		t.Fatal(err)
	}
	wdLink := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(wdLink, filesFolder)); err != nil {
		t.Fatal(err)
	}
	if err := RemoveSessionFiles(wdLink, ws1); err == nil {
		t.Fatalf("expected error removing through symlinked .files")
	}
	if !exists(outsideSub) {
		t.Fatalf("symlink target outside workdir was removed")
	}
}
