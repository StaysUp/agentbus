package filestore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
)

// Disk is a Store in one folder, handed as an os.Root, so no name it makes
// can leave that folder. The file h is at <first two hex of h>/<h>. A Put
// writes to a new file in tmp/, syncs it, and renames it to its name, so a
// stop at any point, a power cut too, leaves the whole file at its name or
// nothing there: two writers of one hash each rename a whole file of the same
// bytes. A Put stopped by a power cut can leave its file in tmp/, which
// nothing reads. Disk is safe for concurrent use, by this process and by
// others on the same folder.
type Disk struct {
	root *os.Root
}

var _ Store = (*Disk)(nil)

// NewDisk is the store in root, a folder of its own: never the blobs folder
// an older release's data folder may still hold. The caller keeps root open
// while it uses the store, and closes it.
func NewDisk(root *os.Root) *Disk { return &Disk{root: root} }

// name is where the file h is kept. h is Valid.
func name(h string) string { return h[:2] + "/" + h }

// Read answers the bytes of the file h, checked against h.
func (d *Disk) Read(ctx context.Context, h string) ([]byte, error) {
	if !Valid(h) {
		return nil, ErrBadHash
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := d.root.Open(name(h))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, ErrStorage
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return nil, ErrDamaged
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxSize+1))
	if err != nil {
		return nil, ErrStorage
	}
	if sum(b) != h {
		return nil, ErrDamaged
	}
	return b, nil
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// Put keeps what r reads as the file h.
func (d *Disk) Put(ctx context.Context, h string, r io.Reader) error {
	if !Valid(h) {
		return ErrBadHash
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := d.root.MkdirAll("tmp", 0o700); err != nil {
		return ErrStorage
	}
	tmp := "tmp/" + rand.Text()
	f, err := d.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return ErrStorage
	}
	placed := false
	defer func() {
		if !placed {
			f.Close()
			d.root.Remove(tmp)
		}
	}()
	if err := copyChecked(ctx, f, r, h); err != nil {
		return err
	}
	if f.Sync() != nil {
		return ErrStorage
	}
	if err := d.root.MkdirAll(h[:2], 0o700); err != nil {
		return ErrStorage
	}
	if err := d.root.Rename(tmp, name(h)); err != nil {
		return ErrStorage
	}
	placed = true
	f.Close()
	// The rename, and the folder it went into, last a power cut once the
	// folders that name them are synced.
	if d.syncDir(h[:2]) != nil || d.syncDir(".") != nil {
		return ErrStorage
	}
	return nil
}

// copyChecked writes what r reads to w, at most MaxSize bytes, and says
// whether it is the content of h.
func copyChecked(ctx context.Context, w io.Writer, r io.Reader, h string) error {
	hw := sha256.New()
	buf := make([]byte, 32<<10)
	var n int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		k, rerr := r.Read(buf)
		if k > 0 {
			if n += int64(k); n > MaxSize {
				return ErrTooBig
			}
			hw.Write(buf[:k])
			if _, err := w.Write(buf[:k]); err != nil {
				return ErrStorage
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
			return ErrReading
		}
	}
	if hex.EncodeToString(hw.Sum(nil)) != h {
		return ErrWrongHash
	}
	return nil
}

func (d *Disk) syncDir(dir string) error {
	f, err := d.root.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// Missing are the hashes of hs with nothing at their name.
func (d *Disk) Missing(ctx context.Context, hs []string) ([]string, error) {
	var out []string
	for _, h := range hs {
		if !Valid(h) {
			return nil, ErrBadHash
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		_, err := d.root.Lstat(name(h))
		if errors.Is(err, fs.ErrNotExist) {
			out = append(out, h)
		} else if err != nil {
			return nil, ErrStorage
		}
	}
	return out, nil
}
