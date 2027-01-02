package filestore_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"syscall"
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
	filestoretest.Run(t, func(t *testing.T) filestoretest.Adapter {
		s, dir := disk(t)
		return filestoretest.Adapter{Store: s, Damage: func(t *testing.T, h string, b []byte) {
			if err := os.WriteFile(filepath.Join(dir, h[:2], h), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}}
	})
}

var content = []byte("a skill's file\n")

// What is at a file's name but is no regular file is damaged: Read says
// ErrDamaged, never waits, and never follows it; Missing says it is held, as
// Read does. A Put puts each right by rename, but a folder.
func TestDiskNeverAnswersWhatIsNoFile(t *testing.T) {
	ctx := context.Background()
	h := filestoretest.Hash(content)
	for _, c := range []struct {
		what   string
		make   func(t *testing.T, dir, p string)
		mended bool
	}{
		{"a folder", func(t *testing.T, dir, p string) { must(t, os.Mkdir(p, 0o700)) }, false},
		{"a pipe", func(t *testing.T, dir, p string) { must(t, syscall.Mkfifo(p, 0o600)) }, true},
		{"a link to nothing", func(t *testing.T, dir, p string) { must(t, os.Symlink("nothing", p)) }, true},
		{"a link to the right bytes", func(t *testing.T, dir, p string) {
			must(t, os.MkdirAll(filepath.Join(dir, "elsewhere"), 0o700))
			must(t, os.WriteFile(filepath.Join(dir, "elsewhere", "f"), content, 0o600))
			must(t, os.Symlink("../elsewhere/f", p))
		}, true},
	} {
		t.Run(c.what, func(t *testing.T) {
			s, dir := disk(t)
			must(t, os.MkdirAll(filepath.Join(dir, h[:2]), 0o700))
			c.make(t, dir, filepath.Join(dir, h[:2], h))
			// A Read that waits is ended by the test binary's -timeout.
			done := make(chan error, 1)
			go func() {
				b, err := s.Read(ctx, h)
				if b != nil {
					err = errors.New("bytes answered")
				}
				done <- err
			}()
			if err := <-done; !errors.Is(err, filestore.ErrDamaged) {
				t.Fatalf("read = %v, want ErrDamaged and no bytes", err)
			}
			if m, err := s.Missing(ctx, []string{h}); err != nil || len(m) != 0 {
				t.Fatalf("missing = %v, %v; want it held, as Read says", m, err)
			}
			err := s.Put(ctx, h, bytes.NewReader(content))
			if !c.mended {
				if !errors.Is(err, filestore.ErrStorage) {
					t.Fatalf("put over a folder = %v, want ErrStorage", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("put again: %v", err)
			}
			if b, err := s.Read(ctx, h); err != nil || !bytes.Equal(b, content) {
				t.Fatalf("read after put again = %q, %v", b, err)
			}
		})
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// While a Put is under way its file is in tmp, and once it ends, whole at
// its name.
func TestDiskWritesInTmpThenRenames(t *testing.T) {
	ctx := context.Background()
	s, dir := disk(t)
	h := filestoretest.Hash(content)
	r := &held{first: content[:4], rest: content[4:], read: make(chan struct{}), resume: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- s.Put(ctx, h, r) }()
	<-r.read
	tmp, _ := os.ReadDir(filepath.Join(dir, "tmp"))
	_, err := os.Lstat(filepath.Join(dir, h[:2], h))
	close(r.resume)
	if len(tmp) != 1 {
		t.Errorf("tmp during the put holds %d files, want the one being written", len(tmp))
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("at the name during the put: %v, want nothing", err)
	}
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

// A file past MaxSize is damaged even where its name is the hash of its first
// bytes, as many as Read reads: a part is never answered as the whole.
func TestDiskNeverAnswersAPartOfAFile(t *testing.T) {
	s, dir := disk(t)
	part := bytes.Repeat([]byte{'x'}, filestore.MaxSize+1)
	h := filestoretest.Hash(part)
	if err := os.Mkdir(filepath.Join(dir, h[:2]), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, more := range []string{"", "more"} {
		if err := os.WriteFile(filepath.Join(dir, h[:2], h), append(bytes.Clone(part), more...), 0o600); err != nil {
			t.Fatal(err)
		}
		if b, err := s.Read(context.Background(), h); !errors.Is(err, filestore.ErrDamaged) || b != nil {
			t.Fatalf("read with %q after the part = %d bytes, %v; want ErrDamaged and none", more, len(b), err)
		}
	}
}

// Read needs no more than the right to read: a copy of the store kept read
// only, such as a backup, is read too.
func TestDiskReadsAFileItMayOnlyRead(t *testing.T) {
	s, dir := disk(t)
	h := filestoretest.Hash(content)
	must(t, s.Put(context.Background(), h, bytes.NewReader(content)))
	must(t, os.Chmod(filepath.Join(dir, h[:2], h), 0o400))
	if b, err := s.Read(context.Background(), h); err != nil || !bytes.Equal(b, content) {
		t.Fatalf("read = %q, %v", b, err)
	}
}
