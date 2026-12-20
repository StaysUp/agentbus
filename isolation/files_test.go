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
	wsID := "ws_files0000000001"
	// Place a file BEFORE Open (pre-Turn-1 / post-put-away upload): Open must preserve it.
	dir := SessionFilesDir(wd, wsID, "ses_1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	img := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(img, []byte("pngdata"), 0o600); err != nil {
		t.Fatal(err)
	}
	b := copyBackend{}
	s, err := b.Open(Request{ID: wsID, Workdir: wd, Folder: src})
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(img)
	if err != nil || string(got) != "pngdata" {
		t.Fatalf("Open deleted pre-uploaded session file: err=%v got=%q", err, got)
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

func TestFailedOpenPreservesSessionFiles(t *testing.T) {
	// Clear PATH so cloneTree succeeds on a plain folder and initShadow fails
	// deterministically when invoking git.
	t.Setenv("PATH", t.TempDir())

	t.Run("single folder", func(t *testing.T) {
		src := t.TempDir()
		if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("hello\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		wd := t.TempDir()
		wsID := "ws_files0000000003"
		dir := SessionFilesDir(wd, wsID, "ses_1")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		img := filepath.Join(dir, "shot.png")
		if err := os.WriteFile(img, []byte("pngdata"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := (copyBackend{}).Open(Request{ID: wsID, Workdir: wd, Folder: src}); err == nil {
			t.Fatal("expected Open to fail when git is unavailable")
		}
		got, err := os.ReadFile(img)
		if err != nil || string(got) != "pngdata" {
			t.Fatalf("failed Open deleted pre-uploaded session file: err=%v got=%q", err, got)
		}
	})

	t.Run("places", func(t *testing.T) {
		srcA := t.TempDir()
		srcB := t.TempDir()
		if err := os.WriteFile(filepath.Join(srcA, "a.txt"), []byte("a\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(srcB, "b.txt"), []byte("b\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		wd := t.TempDir()
		wsID := "ws_files0000000004"
		dir := SessionFilesDir(wd, wsID, "ses_2")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		img := filepath.Join(dir, "shot.png")
		if err := os.WriteFile(img, []byte("pngdata"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := (copyBackend{}).Open(Request{
			ID:      wsID,
			Workdir: wd,
			Places: []Place{
				{Name: "a", Folder: srcA},
				{Name: "b", Folder: srcB},
			},
		})
		if err == nil {
			t.Fatal("expected openPlaces to fail when git is unavailable")
		}
		got, err := os.ReadFile(img)
		if err != nil || string(got) != "pngdata" {
			t.Fatalf("failed openPlaces deleted pre-uploaded session file: err=%v got=%q", err, got)
		}
	})
}
