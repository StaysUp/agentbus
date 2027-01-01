package filestore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// The entry can change between Read's look and its open: a pipe put there
// then is not waited on, and a link to the right bytes is not followed.
func TestDiskReadChecksWhatItOpened(t *testing.T) {
	content := []byte("a skill's file\n")
	s := sha256.Sum256(content)
	h := hex.EncodeToString(s[:])
	for _, c := range []struct {
		what string
		swap func(dir, p string) error
	}{
		{"to a pipe", func(dir, p string) error { return syscall.Mkfifo(p, 0o600) }},
		{"to a link to the right bytes", func(dir, p string) error { return os.Symlink("../f", p) }},
	} {
		t.Run(c.what, func(t *testing.T) {
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			d := NewDisk(root)
			// Made first, so it is never the file the look saw.
			if err := os.WriteFile(filepath.Join(dir, "f"), content, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := d.Put(context.Background(), h, bytes.NewReader(content)); err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(dir, h[:2], h)
			d.looked = func() {
				if err := os.Remove(p); err != nil {
					t.Error(err)
				}
				if err := c.swap(dir, p); err != nil {
					t.Error(err)
				}
			}
			// A Read that waits is ended by the test binary's -timeout.
			b, err := d.Read(context.Background(), h)
			if !errors.Is(err, ErrDamaged) || b != nil {
				t.Fatalf("read = %q, %v; want ErrDamaged and no bytes", b, err)
			}
		})
	}
}
