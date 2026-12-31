package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/staysup/agentbus/store"
)

// The files beside a record at path: the new one while it is written and
// checked, and the old one once the new one is in place.
func partOf(path string) string { return path + ".new-0.8.0" }
func keptOf(path string) string { return path + ".before-0.8.0" }

// floor is the free space the program leaves on the disk.
const floor = 1 << 30

var errStopped = errors.New("stopped. The record is as it was; run this again to start over")

type upgrade struct {
	out  io.Writer
	free func(folder string) (int64, error)
	now  func() time.Time
	stop func() bool
	// at, in tests, is told of each step before it is taken, and fails the run
	// there with the error it answers.
	at func(step string) error
}

func (u *upgrade) step(name string) error {
	if u.stop != nil && u.stop() {
		return errStopped
	}
	if u.at != nil {
		return u.at(name)
	}
	return nil
}

func (u *upgrade) run(folders []string) error {
	var paths []string
	for _, f := range folders {
		p, err := recordIn(f)
		if err != nil {
			return err
		}
		paths = append(paths, p)
	}
	// Every lock first, so nothing is written while one of them is in use.
	for _, p := range paths {
		unlock, err := lock(p)
		if err != nil {
			return err
		}
		defer unlock()
	}
	for _, p := range paths {
		if err := u.record(p); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
	}
	u.say("Done. Start agentbus again. It makes the search index again in the background: until that is done, a search is slower.")
	return nil
}

// lock takes the lock the service or runner holds while it runs, so none
// starts before this is done.
func lock(path string) (func(), error) {
	f, err := os.OpenFile(path+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("the lock of %s could not be opened: %w", path, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("agentbus is running on %s: stop agentbus up, agentbus server and the runner, wait until a runner's last turn has ended, then run this again. Nothing was changed", path)
	}
	return func() { f.Close() }, nil
}

func (u *upgrade) record(path string) error {
	switch err := store.CheckShape(path); {
	case err == nil:
		u.say("%s is upgraded already. Nothing was changed.", path)
		return nil
	case errors.Is(err, store.ErrOtherShape):
		return errors.New("this record is of a release this program does not know, such as a later one. Nothing was changed")
	case !errors.Is(err, store.ErrOldShape):
		return err
	}
	kept, part := keptOf(path), partOf(path)
	// A run that stopped between its last two steps left the old record under
	// both names.
	linked := sameFile(path, kept)
	if _, err := os.Lstat(kept); err == nil && !linked {
		return fmt.Errorf("%s is there already, and is another file: move it away first. Nothing was changed", kept)
	}
	if _, err := os.Lstat(path + "-journal"); err == nil {
		return errors.New("an open of this record was cut short (events.db-journal): start the release you had once, stop it, then run this again. Nothing was changed")
	}
	// What an earlier run of this program left is not whole. It is this
	// program's own file, never the record.
	if err := os.Remove(part); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("the part an earlier run wrote could not be removed: %w", err)
	}
	size, err := fileSize(path)
	if err != nil {
		return err
	}
	if fi, err := os.Stat(path + "-wal"); err == nil {
		size += fi.Size()
	}
	dir := filepath.Dir(path)
	free, err := u.free(dir)
	if err != nil {
		return err
	}
	if need := size/2 + floor; free < need {
		return fmt.Errorf("the disk has %s free, and this needs %s: the new record is written beside the old one, which stays. Free some room, then run this again. Nothing was changed", gb(free), gb(need))
	}
	// What a stop left in the write-ahead log goes into the file, as any start of
	// agentbus does, so the one file is the whole record.
	if fi, err := os.Stat(path + "-wal"); err == nil && fi.Size() > 0 {
		if err := store.CheckpointFile(path); err != nil {
			return errors.New("the record's write-ahead log could not be moved into it: is something reading the record?")
		}
	}
	if size, err = fileSize(path); err != nil {
		return err
	}
	began := u.now()
	u.say("%s: %s. Writing the new record beside it. This takes about a minute for each 2 GB.", path, gb(size))
	if err := u.build(path, part, dir); err != nil {
		if rmErr := os.Remove(part); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return fmt.Errorf("%w. The part it wrote, %s, could not be removed", err, part)
		}
		return err
	}
	after, err := fileSize(part)
	if err != nil {
		return err
	}
	// The old record gets its second name, then the new one takes the first: at
	// every moment events.db is a whole record.
	if err := u.step("link"); err != nil {
		return err
	}
	if !linked {
		if err := os.Link(path, kept); err != nil {
			return fmt.Errorf("the old record could not be kept as %s, so it stays in place: %w", kept, err)
		}
	}
	if err := syncFolder(dir); err != nil {
		return err
	}
	if err := u.step("rename"); err != nil {
		return err
	}
	if err := os.Rename(part, path); err != nil {
		return fmt.Errorf("the new record could not be put in place, so the old one stays: %w", err)
	}
	if err := syncFolder(dir); err != nil {
		return err
	}
	u.say("Every row was checked. The record was %s and is %s now, in %s.", gb(size), gb(after), u.now().Sub(began).Round(time.Second))
	u.say("The old record is %s. To go back: stop agentbus. Move %s out of its folder, and the files ending in -wal and -shm beside it if they are there. Rename the old record to events.db, and start the release you had. What was recorded since is not in it.", kept, path)
	return nil
}

// build writes the new record at part and checks it. Neither touches the old one.
func (u *upgrade) build(path, part, dir string) error {
	if err := u.write(path, part, dir); err != nil {
		return err
	}
	f, err := os.OpenFile(part, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("the new record could not be written to the disk: %w", err)
	}
	u.say("Checking every row against the old record.")
	if err := u.check(path, part); err != nil {
		return fmt.Errorf("the record was not changed: %w", err)
	}
	return nil
}

func sameFile(a, b string) bool {
	x, err := os.Lstat(a)
	if err != nil {
		return false
	}
	y, err := os.Lstat(b)
	return err == nil && os.SameFile(x, y)
}

func fileSize(path string) (int64, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

func syncFolder(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func gb(n int64) string {
	if n < 1e8 {
		return strconv.FormatFloat(float64(n)/1e6, 'f', 1, 64) + " MB"
	}
	return strconv.FormatFloat(float64(n)/1e9, 'f', 1, 64) + " GB"
}
