// Package filestoretest is the set of tests every adapter of
// filestore.Store passes. An adapter's own tests call Run with a function
// that makes a new, empty store of it for each test.
package filestoretest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/staysup/agentbus/filestore"
)

// Hash is the name of b in a store.
func Hash(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// Run runs the set against stores newStore makes, a new, empty one for each
// test.
func Run(t *testing.T, newStore func(t *testing.T) filestore.Store) {
	ctx := context.Background()
	content := []byte("# instructions\nbe brief\n")
	h := Hash(content)

	t.Run("a file put is read back, and no longer missing", func(t *testing.T) {
		s := newStore(t)
		if err := s.Put(ctx, h, bytes.NewReader(content)); err != nil {
			t.Fatalf("put: %v", err)
		}
		got, err := s.Read(ctx, h)
		if err != nil || !bytes.Equal(got, content) {
			t.Fatalf("read = %q, %v; want %q", got, err, content)
		}
		if m, err := s.Missing(ctx, []string{h}); err != nil || len(m) != 0 {
			t.Fatalf("missing = %v, %v; want none", m, err)
		}
	})

	t.Run("missing are those not held, in the order asked", func(t *testing.T) {
		s := newStore(t)
		a, b, c := Hash([]byte("a")), Hash([]byte("b")), Hash([]byte("c"))
		if err := s.Put(ctx, b, strings.NewReader("b")); err != nil {
			t.Fatal(err)
		}
		m, err := s.Missing(ctx, []string{c, b, a})
		if err != nil || !slices.Equal(m, []string{c, a}) {
			t.Fatalf("missing = %v, %v; want [c a]", m, err)
		}
		if m, err := s.Missing(ctx, nil); err != nil || len(m) != 0 {
			t.Fatalf("missing of none = %v, %v", m, err)
		}
	})

	t.Run("a file not held is not found", func(t *testing.T) {
		s := newStore(t)
		if _, err := s.Read(ctx, h); !errors.Is(err, filestore.ErrNotFound) {
			t.Fatalf("read = %v, want ErrNotFound", err)
		}
	})

	t.Run("the empty file is a file", func(t *testing.T) {
		s := newStore(t)
		e := Hash(nil)
		if err := s.Put(ctx, e, bytes.NewReader(nil)); err != nil {
			t.Fatalf("put: %v", err)
		}
		if got, err := s.Read(ctx, e); err != nil || len(got) != 0 {
			t.Fatalf("read = %q, %v", got, err)
		}
	})

	t.Run("content of another hash is refused and not kept", func(t *testing.T) {
		s := newStore(t)
		err := s.Put(ctx, h, strings.NewReader("other bytes"))
		if !errors.Is(err, filestore.ErrWrongHash) {
			t.Fatalf("put = %v, want ErrWrongHash", err)
		}
		if _, err := s.Read(ctx, h); !errors.Is(err, filestore.ErrNotFound) {
			t.Fatalf("read after = %v, want ErrNotFound", err)
		}
		if m, _ := s.Missing(ctx, []string{h}); len(m) != 1 {
			t.Fatalf("missing after = %v, want it", m)
		}
	})

	t.Run("a file of 1 MiB is kept, one byte more is refused", func(t *testing.T) {
		s := newStore(t)
		full := bytes.Repeat([]byte{'x'}, filestore.MaxSize)
		if err := s.Put(ctx, Hash(full), bytes.NewReader(full)); err != nil {
			t.Fatalf("put of MaxSize: %v", err)
		}
		if got, err := s.Read(ctx, Hash(full)); err != nil || !bytes.Equal(got, full) {
			t.Fatalf("read of MaxSize: %d bytes, %v", len(got), err)
		}
		over := append(full, 'x')
		if err := s.Put(ctx, Hash(over), bytes.NewReader(over)); !errors.Is(err, filestore.ErrTooBig) {
			t.Fatalf("put of MaxSize+1 = %v, want ErrTooBig", err)
		}
		if m, _ := s.Missing(ctx, []string{Hash(over)}); len(m) != 1 {
			t.Fatal("the file too big is held")
		}
	})

	t.Run("what is not a hash is refused by every call", func(t *testing.T) {
		s := newStore(t)
		for _, bad := range []string{"", strings.ToUpper(h), h[:63], h + "0", "../" + h[3:], h[:2] + "/" + h[3:], "tmp"} {
			if err := s.Put(ctx, bad, bytes.NewReader(content)); !errors.Is(err, filestore.ErrBadHash) {
				t.Errorf("put %q = %v, want ErrBadHash", bad, err)
			}
			if _, err := s.Read(ctx, bad); !errors.Is(err, filestore.ErrBadHash) {
				t.Errorf("read %q = %v, want ErrBadHash", bad, err)
			}
			if _, err := s.Missing(ctx, []string{h, bad}); !errors.Is(err, filestore.ErrBadHash) {
				t.Errorf("missing %q = %v, want ErrBadHash", bad, err)
			}
		}
	})

	t.Run("a content that cannot be read to its end is not kept", func(t *testing.T) {
		s := newStore(t)
		r := io.MultiReader(bytes.NewReader(content[:5]), failing{})
		if err := s.Put(ctx, h, r); !errors.Is(err, filestore.ErrReading) {
			t.Fatalf("put = %v, want ErrReading", err)
		}
		if _, err := s.Read(ctx, h); !errors.Is(err, filestore.ErrNotFound) {
			t.Fatalf("read after = %v, want ErrNotFound", err)
		}
	})

	t.Run("a put stopped by its context keeps nothing", func(t *testing.T) {
		s := newStore(t)
		cctx, cancel := context.WithCancel(ctx)
		// The first read arrives, then the context ends before the next.
		r := &cancelling{r: bytes.NewReader(content), after: 5, cancel: cancel}
		if err := s.Put(cctx, h, r); !errors.Is(err, context.Canceled) {
			t.Fatalf("put = %v, want context.Canceled", err)
		}
		if _, err := s.Read(ctx, h); !errors.Is(err, filestore.ErrNotFound) {
			t.Fatalf("read after = %v, want ErrNotFound", err)
		}
	})

	t.Run("every call answers an ended context's error", func(t *testing.T) {
		s := newStore(t)
		if err := s.Put(ctx, h, bytes.NewReader(content)); err != nil {
			t.Fatal(err)
		}
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := s.Read(cctx, h); !errors.Is(err, context.Canceled) {
			t.Errorf("read = %v", err)
		}
		if _, err := s.Missing(cctx, []string{h}); !errors.Is(err, context.Canceled) {
			t.Errorf("missing = %v", err)
		}
		if err := s.Put(cctx, h, bytes.NewReader(content)); !errors.Is(err, context.Canceled) {
			t.Errorf("put = %v", err)
		}
	})

	t.Run("a put of a file held again is fine", func(t *testing.T) {
		s := newStore(t)
		for range 2 {
			if err := s.Put(ctx, h, bytes.NewReader(content)); err != nil {
				t.Fatalf("put: %v", err)
			}
		}
		if got, err := s.Read(ctx, h); err != nil || !bytes.Equal(got, content) {
			t.Fatalf("read = %q, %v", got, err)
		}
	})

	t.Run("writers of one hash at once all succeed, and the file is whole", func(t *testing.T) {
		s := newStore(t)
		big := bytes.Repeat([]byte("0123456789abcdef"), filestore.MaxSize/16)
		bh := Hash(big)
		var wg sync.WaitGroup
		errs := make([]error, 8)
		for i := range errs {
			wg.Go(func() { errs[i] = s.Put(ctx, bh, bytes.NewReader(big)) })
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Errorf("writer %d: %v", i, err)
			}
		}
		if got, err := s.Read(ctx, bh); err != nil || !bytes.Equal(got, big) {
			t.Fatalf("read: %d bytes, %v", len(got), err)
		}
	})

	t.Run("no error names the hash or the content", func(t *testing.T) {
		s := newStore(t)
		secret := []byte("sk-not-a-real-secret")
		sh := Hash(secret)
		var errs []error
		_, err := s.Read(ctx, sh)
		errs = append(errs, err)
		errs = append(errs, s.Put(ctx, sh, strings.NewReader("sk-other-content")))
		errs = append(errs, s.Put(ctx, sh, io.MultiReader(bytes.NewReader(secret), failing{})))
		_, err = s.Missing(ctx, []string{"sk-" + sh})
		errs = append(errs, err)
		for _, err := range errs {
			if err == nil {
				t.Fatal("a call that must fail did not")
			}
			msg := err.Error()
			if strings.Contains(msg, sh[:8]) || strings.Contains(msg, "sk-") {
				t.Errorf("error %q names the hash or the content", msg)
			}
		}
	})
}

// failing is a reader whose read fails, with a text no error of the store
// may pass on.
type failing struct{}

func (failing) Read([]byte) (int, error) { return 0, errors.New("sk-read failed") }

// cancelling reads from r, at most after bytes at a time, and calls cancel
// after its first read.
type cancelling struct {
	r      io.Reader
	after  int
	cancel func()
	done   bool
}

func (c *cancelling) Read(p []byte) (int, error) {
	if c.done {
		return c.r.Read(p)
	}
	c.done = true
	n, err := c.r.Read(p[:min(len(p), c.after)])
	c.cancel()
	return n, err
}
