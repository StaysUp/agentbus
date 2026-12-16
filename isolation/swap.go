package isolation

// The two renames an update's write is made of (inturn.go). Both are one
// step for every other process, and neither ever drops a file:
//
//	swap   two names trade places: the new file takes the name, and the
//	       file that had it is still there, under the other name, to be
//	       looked at.
//	place  a name is given to a file only when nothing has it.
//
// On macOS they are renameatx_np with RENAME_SWAP and RENAME_EXCL; on Linux
// renameat2 with RENAME_EXCHANGE and RENAME_NOREPLACE. Plain rename(2), which
// git and most editors replace a file with, is one step too, but it unlinks
// the file that had the name: whatever another process wrote to it since it
// was last read is gone, unseen. An update needs the displaced file back.
//
// The other name is never in the copy. An update stages its new files in a
// folder of the copy's state, outside the copy and on its disk
// (Space.updateStageDir), under short names of its own, and the file a swap
// displaces lands there. So nothing of AgentBus's own is ever a file of the
// copy, whatever stops the write: no apply can carry a leftover into the
// person's folder, and a long file name gets no longer.
//
// Both act on names inside open folders, never on a path, so no link above
// them is followed. A disk without them, or a staging folder on another
// disk than the copy, gets no update during a turn (ErrNoSwap): there is no
// fallback to a write that could lose a change.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// ErrNoSwap: files cannot be swapped into the copy in one step, on its
// disk or from the staging folder, so a running turn's update is refused.
// Nothing was changed.
var ErrNoSwap = errors.New("files cannot be swapped into the copy in one step on this disk, so the folder's changes cannot be taken in safely while a turn runs")

// noSwap says err is a disk's or a system's answer that it has no such
// rename, or that the two names are on two disks.
func noSwap(err error) bool {
	return errors.Is(err, errors.ErrUnsupported) || errors.Is(err, syscall.EINVAL) ||
		errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.EXDEV)
}

// updateStageDir is where an update stages the files it swaps into the
// copy, and where the files it displaces land: in the copy's state, never
// in the copy.
func (s *Space) updateStageDir() string { return filepath.Join(s.state(), "update-stage") }

// stageName is the name path p's file has in the staging folder for update
// id: short whatever p's length, and the same each time, so a write that
// was stopped finds what it left.
func stageName(p, id string) string {
	h := sha256.Sum256([]byte(p))
	return hex.EncodeToString(h[:16]) + "." + id
}

// diskID is diskOf; a test puts two disks in its place.
var diskID = diskOf

// canSwap checks an update can swap files from s's staging folder into its
// copy: the two are on one disk, and that disk has both renames, tried
// once on files of its own in the staging folder. It writes nothing in the
// copy. ErrNoSwap otherwise.
func canSwap(s *Space, id string) error {
	stage := s.updateStageDir()
	if err := os.MkdirAll(stage, 0o700); err != nil {
		return err
	}
	sd, err := diskID(stage)
	if errors.Is(err, errors.ErrUnsupported) {
		return ErrNoSwap
	}
	if err != nil {
		return err
	}
	cd, err := diskID(s.Dir)
	if err != nil {
		return err
	}
	if sd != cd {
		return ErrNoSwap
	}
	root, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer root.Close()
	d, err := root.Open(".")
	if err != nil {
		return err
	}
	defer d.Close()
	a, b, c := "probe-a."+id, "probe-b."+id, "probe-c."+id
	defer func() {
		for _, n := range []string{a, b, c} {
			root.Remove(n)
		}
	}()
	for _, n := range []string{a, b} {
		f, err := root.OpenFile(n, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		f.Close()
	}
	for _, err := range []error{swapRename(d, a, d, b), renamePlace(d, a, d, c)} {
		if noSwap(err) {
			return ErrNoSwap
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// openDir opens the folder that holds path p of the copy, through root.
func openDir(root *os.Root, p string) (*os.File, error) {
	return root.Open(filepath.Dir(filepath.FromSlash(p)))
}
