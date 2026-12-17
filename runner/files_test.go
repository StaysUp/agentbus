package runner

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteSessionFilePermissionsAndContainment(t *testing.T) {
	t.Parallel()
	wd := t.TempDir()
	data := []byte("\x89PNG\r\n\x1a\nhello")
	p, err := writeSessionFile(wd, "ws_1", "ses_1", "f_12345678-shot.png", data)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("content mismatch: got %q", got)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 0600", fi.Mode().Perm())
	}
	// Refuses to overwrite an existing file (O_EXCL).
	if _, err := writeSessionFile(wd, "ws_1", "ses_1", "f_12345678-shot.png", data); err == nil {
		t.Fatal("expected O_EXCL error overwriting existing session file")
	}
	// Refuses symlink escape inside Workdir via os.Root.
	outside := t.TempDir()
	wd2 := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(wd2, ".files")); err != nil {
		t.Fatal(err)
	}
	if _, err := writeSessionFile(wd2, "ws_1", "ses_1", "f_12345678-shot.png", data); err == nil {
		t.Fatal("expected error writing through symlinked .files dir")
	}
}
