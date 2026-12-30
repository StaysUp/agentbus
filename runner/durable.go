package runner

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// durable writes the runner's own state files (a turn's place, a kept end, an
// outbox entry, the runner's identity) so that a power cut leaves each one
// whole or not there (#805). Each is written to a temp name and flushed
// (write), renamed into place by its caller, and then its folder is flushed
// (named). Without the flushes, ext4 can put the rename on the disk before
// the bytes, and the runner found an empty file after the cut.
//
// The rename stays at each call site, where TestOnlyReclaimRemoves sees it.
type durable struct {
	// sync flushes an open file or folder: nil is File.Sync, and a test sees
	// each one or makes it fail.
	sync func(*os.File) error
}

func (d durable) flush(f *os.File) error {
	if d.sync != nil {
		return d.sync(f)
	}
	return f.Sync()
}

// write writes b to p, 0600, and flushes it to the disk.
func (d durable) write(p string, b []byte) error {
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = d.flush(f)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// named flushes folder dir's entries (names made or renamed in it), and its
// parent's, which holds dir's own name when dir was just made. Also when
// nothing changed since the last call: the call that changed it may have
// failed here. A parent this user may not read is passed over: dir was made
// there by another, before, as a home folder is.
//
// Measured 2026-12-30: a write and its named cost about 1 ms more than an
// unflushed one on a Linux VM's ext4, and about 10 ms on a Mac, where Sync has
// the drive empty its cache. A turn makes about three before its agent starts
// (markRan, openOutbox), and one for each batch of its record.
func (d durable) named(dir string) error {
	if err := d.folder(dir); err != nil {
		return err
	}
	if err := d.folder(filepath.Dir(dir)); err != nil && !errors.Is(err, fs.ErrPermission) {
		return err
	}
	return nil
}

// folder flushes the names in dir. A file system that cannot flush a folder says
// so with EINVAL or ENOTSUP, as some network ones do: there is no more to do there,
// and it is no reason to start no turn.
func (d durable) folder(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := d.flush(f); err != nil && !errors.Is(err, syscall.EINVAL) && !errors.Is(err, syscall.ENOTSUP) {
		return err
	}
	return nil
}
