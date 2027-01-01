package filestore_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/staysup/agentbus/filestore"
	"github.com/staysup/agentbus/filestore/filestoretest"
)

// disk is a Disk in a new folder, and that folder.
func disk(t *testing.T) (*filestore.Disk, string) {
	t.Helper()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return filestore.NewDisk(root), dir
}

func TestDiskPassesTheSet(t *testing.T) {
	filestoretest.Run(t, func(t *testing.T) filestore.Store {
		s, _ := disk(t)
		return s
	})
}

var content = []byte("a skill's file\n")

// A file whose bytes on disk no longer match its name is never answered:
// Read says ErrDamaged, whatever the damage, and a Put of the right bytes
// puts it right.
func TestDiskNeverAnswersADamagedFile(t *testing.T) {
	ctx := context.Background()
	h := filestoretest.Hash(content)
	for _, c := range []struct {
		what   string
		damage func(p string) error
	}{
		{"a byte changed", func(p string) error { return os.WriteFile(p, []byte("a skill's filE\n"), 0o600) }},
		{"cut short", func(p string) error { return os.WriteFile(p, content[:4], 0o600) }},
		{"emptied", func(p string) error { return os.WriteFile(p, nil, 0o600) }},
		{"grown past 1 MiB", func(p string) error {
			return os.WriteFile(p, append(bytes.Repeat([]byte{'x'}, filestore.MaxSize), content...), 0o600)
		}},
		{"a folder in its place", func(p string) error {
			if err := os.Remove(p); err != nil {
				return err
			}
			return os.Mkdir(p, 0o700)
		}},
	} {
		t.Run(c.what, func(t *testing.T) {
			s, dir := disk(t)
			if err := s.Put(ctx, h, bytes.NewReader(content)); err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(dir, h[:2], h)
			if err := c.damage(p); err != nil {
				t.Fatal(err)
			}
			if b, err := s.Read(ctx, h); !errors.Is(err, filestore.ErrDamaged) || b != nil {
				t.Fatalf("read = %q, %v; want ErrDamaged and no bytes", b, err)
			}
			if c.what == "a folder in its place" {
				return // a Put cannot rename over a folder: the store's owner must look
			}
			if err := s.Put(ctx, h, bytes.NewReader(content)); err != nil {
				t.Fatalf("put again: %v", err)
			}
			if b, err := s.Read(ctx, h); err != nil || !bytes.Equal(b, content) {
				t.Fatalf("read after put again = %q, %v", b, err)
			}
		})
	}
}

// While a Put is under way nothing is at its name: the file appears whole,
// by rename, or not at all.
func TestDiskNothingAtTheNameBeforeThePutEnds(t *testing.T) {
	ctx := context.Background()
	s, dir := disk(t)
	h := filestoretest.Hash(content)
	r := &held{first: content[:4], rest: content[4:], read: make(chan struct{}), resume: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- s.Put(ctx, h, r) }()
	<-r.read
	if m, err := s.Missing(ctx, []string{h}); err != nil || len(m) != 1 {
		t.Errorf("missing during the put = %v, %v; want it", m, err)
	}
	if _, err := s.Read(ctx, h); !errors.Is(err, filestore.ErrNotFound) {
		t.Errorf("read during the put = %v, want ErrNotFound", err)
	}
	tmp, _ := os.ReadDir(filepath.Join(dir, "tmp"))
	if len(tmp) != 1 {
		t.Errorf("tmp during the put holds %d files, want the one being written", len(tmp))
	}
	close(r.resume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, h[:2], h)); err != nil || !bytes.Equal(b, content) {
		t.Fatalf("the file at its name = %q, %v", b, err)
	}
}

// held answers first, says so on read, and answers rest once resume closes.
type held struct {
	first, rest  []byte
	read, resume chan struct{}
	n            int
}

func (h *held) Read(p []byte) (int, error) {
	h.n++
	switch h.n {
	case 1:
		return copy(p, h.first), nil
	case 2:
		close(h.read)
		<-h.resume
		return copy(p, h.rest), nil
	}
	return 0, io.EOF
}

// A Put that fails leaves nothing behind in tmp; one that succeeds neither.
func TestDiskLeavesNoPartFile(t *testing.T) {
	ctx := context.Background()
	s, dir := disk(t)
	h := filestoretest.Hash(content)
	if err := s.Put(ctx, h, bytes.NewReader([]byte("wrong"))); err == nil {
		t.Fatal("a put of the wrong bytes succeeded")
	}
	over := bytes.Repeat([]byte{1}, filestore.MaxSize+1)
	if err := s.Put(ctx, filestoretest.Hash(over), bytes.NewReader(over)); err == nil {
		t.Fatal("a put past 1 MiB succeeded")
	}
	if err := s.Put(ctx, h, bytes.NewReader(content)); err != nil {
		t.Fatal(err)
	}
	if tmp, err := os.ReadDir(filepath.Join(dir, "tmp")); err != nil || len(tmp) != 0 {
		t.Fatalf("tmp holds %d files, %v; want none", len(tmp), err)
	}
}

// What a power cut leaves in tmp is never read as a file.
func TestDiskReadsNothingLeftInTmp(t *testing.T) {
	ctx := context.Background()
	s, dir := disk(t)
	h := filestoretest.Hash(content)
	if err := os.MkdirAll(filepath.Join(dir, "tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{h, "left"} {
		if err := os.WriteFile(filepath.Join(dir, "tmp", n), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if m, err := s.Missing(ctx, []string{h}); err != nil || len(m) != 1 {
		t.Fatalf("missing = %v, %v; want it", m, err)
	}
	if _, err := s.Read(ctx, h); !errors.Is(err, filestore.ErrNotFound) {
		t.Fatalf("read = %v, want ErrNotFound", err)
	}
	if err := s.Put(ctx, h, bytes.NewReader(content)); err != nil {
		t.Fatal(err)
	}
}

// Two stores on one folder, as two processes would have, write one hash at
// once, and both succeed.
func TestDiskTwoHandlesOnOneFolder(t *testing.T) {
	ctx := context.Background()
	a, dir := disk(t)
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	b := filestore.NewDisk(root)
	big := bytes.Repeat([]byte("two writers "), filestore.MaxSize/12)
	h := filestoretest.Hash(big)
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		s := a
		if i%2 == 1 {
			s = b
		}
		wg.Go(func() { errs[i] = s.Put(ctx, h, bytes.NewReader(big)) })
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("writer %d: %v", i, err)
		}
	}
	if got, err := b.Read(ctx, h); err != nil || !bytes.Equal(got, big) {
		t.Fatalf("read: %d bytes, %v", len(got), err)
	}
}

// No name the store makes leaves its folder: a link at a file's folder that
// points out of it is refused, and nothing is written there.
func TestDiskStaysInItsFolder(t *testing.T) {
	ctx := context.Background()
	s, dir := disk(t)
	out := t.TempDir()
	h := filestoretest.Hash(content)
	if err := os.Symlink(out, filepath.Join(dir, h[:2])); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, h, bytes.NewReader(content)); !errors.Is(err, filestore.ErrStorage) {
		t.Fatalf("put = %v, want ErrStorage", err)
	}
	if e, _ := os.ReadDir(out); len(e) != 0 {
		t.Fatalf("the put wrote %d files out of its folder", len(e))
	}
}
