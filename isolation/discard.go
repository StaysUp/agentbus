package isolation

// Discard prepares a whole replacement, including the private checkpoint
// state. resetTo may fail after removing files or refs, so it runs only in
// this replacement. The originals do not move until every step succeeds.
//
// Publication keeps the originals beside the candidate, under .discard:
// first the state moves aside, then the copy, then the new copy and state
// take their places. Until the committed marker is written, Load rolls the
// pair back. A missing record during these renames is never a missing copy.
// Recovery needs no phase counter: each original still aside must go back;
// an original no longer aside is already home. Committed backups use the
// existing .removing cleanup, never the copy or its checkpoint lineage.

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// ErrDiscardRecovery refuses use of a copy whose interrupted publication
// cannot yet be rolled back. Its originals remain in the private backup.
var ErrDiscardRecovery = errors.New("isolation: the interrupted discard could not be recovered; the original copy is still saved")

// ErrDiscardEntry names a prerequisite a retry alone cannot fix. Discard
// refuses entries it cannot preserve rather than silently omitting them.
var ErrDiscardEntry = errors.New("the copy contains a socket, device, or other special file that Discard cannot preserve; remove that entry and retry")

var errDiscardStage = errors.New("isolation: a safe replacement for discard could not be prepared")

func (s *Space) discardShadow(ctx context.Context, name string) error {
	unlock := lock(s)
	defer unlock()
	if err := s.recoverDiscard(); err != nil {
		return err
	}
	list, err := s.shadowCheckpoints(ctx)
	if err != nil {
		return err
	}
	if _, ok := findCheckpoint(list, name); !ok {
		return ErrNoCheckpoint
	}
	return s.stageDiscard(ctx, name)
}

func (s *Space) discardDir() string { return filepath.Join(s.Workdir, ".discard", s.ID) }

// discardStep, set by tests, stops a process at a publication boundary.
var discardStep func(string)

func discardedStep(step string) {
	if discardStep != nil {
		discardStep(step)
	}
}

// stageDiscard leaves s unchanged on reset or prune failure. Directories a
// turn made inaccessible regain owner access, as in the old reset path, but
// no working file or private checkpoint is changed.
func (s *Space) stageDiscard(ctx context.Context, name string) error {
	stage := s.discardDir()
	if err := os.MkdirAll(filepath.Dir(stage), 0o700); err != nil {
		return errDiscardStage
	}
	if err := os.Mkdir(stage, 0o700); err != nil {
		return errDiscardStage
	}
	candidate := *s
	candidate.Workdir = filepath.Join(stage, "new")
	candidate.Root = filepath.Join(candidate.Workdir, s.ID)
	rel, err := filepath.Rel(s.Root, s.Dir)
	if err != nil || !filepath.IsLocal(rel) {
		s.retireDiscard()
		return errDiscardStage
	}
	candidate.Dir = filepath.Join(candidate.Root, rel)
	if err := os.MkdirAll(filepath.Dir(candidate.state()), 0o700); err != nil {
		s.retireDiscard()
		return errDiscardStage
	}
	if err := makeTreeWritable(s.Root); err != nil {
		s.retireDiscard()
		return errDiscardStage
	}
	for _, pair := range [][2]string{{s.Root, candidate.Root}, {s.state(), candidate.state()}} {
		if err := discardClone(ctx, pair[0], pair[1]); err != nil {
			s.retireDiscard()
			if errors.Is(err, ErrDiscardEntry) {
				return err
			}
			return errDiscardStage
		}
	}
	if err := candidate.resetTo(ctx, name); err != nil {
		s.retireDiscard()
		// ErrPartialRestore describes only the disposable candidate.
		if errors.Is(err, ErrRepoInTheWay) {
			return ErrRepoInTheWay
		}
		return errDiscardStage
	}
	if err := s.canPublishDiscard(); err != nil {
		s.retireDiscard()
		return errDiscardStage
	}
	result := s.publishDiscard(&candidate)
	if result == nil {
		s.retireDiscard()
	}
	return result
}

// discardClone refuses entries copyTree cannot preserve. In particular a
// socket/device is not silently omitted from the replacement. strictCopy
// also refuses an unreadable file instead of accepting an incomplete copy.
func discardClone(ctx context.Context, from, to string) error {
	// Looked at through a root on from: a turn's process may still swap a
	// folder of the copy for a link while it is read.
	rt, err := os.OpenRoot(from)
	if err != nil {
		return err
	}
	defer rt.Close()
	var check func(dir *os.Root) error
	check = func(dir *os.Root) error {
		names, err := folderNames(dir)
		if err != nil {
			return err
		}
		for _, n := range names {
			if err := ctx.Err(); err != nil {
				return err
			}
			info, err := dir.Lstat(n)
			if err != nil {
				return err
			}
			if !info.IsDir() && !info.Mode().IsRegular() && info.Mode()&fs.ModeSymlink == 0 {
				return ErrDiscardEntry
			}
			if !info.IsDir() {
				continue
			}
			sub, err := openSub(dir, n, info)
			if err != nil {
				return err
			}
			err = check(sub)
			sub.Close()
			if err != nil {
				return err
			}
		}
		return nil
	}
	if err := check(rt); err != nil {
		return err
	}
	_, _, err = cloneTree(context.WithValue(ctx, strictCopy{}, true), from, to)
	return err
}

// moveDiscard uses the same no-replace rename as in-turn updates, so an
// unexpected destination refuses the move rather than overwriting it.
func moveDiscard(from, to string) error {
	fd, err := os.Open(filepath.Dir(from))
	if err != nil {
		return err
	}
	defer fd.Close()
	td, err := os.Open(filepath.Dir(to))
	if err != nil {
		return err
	}
	defer td.Close()
	return renamePlace(fd, filepath.Base(from), td, filepath.Base(to))
}

func (s *Space) canPublishDiscard() error {
	stage := s.discardDir()
	disk, err := diskID(stage)
	if err != nil {
		return err
	}
	for _, path := range []string{s.Root, s.state()} {
		d, err := diskID(path)
		if err != nil || d != disk {
			return errDiscardStage
		}
	}
	from, to := filepath.Join(stage, "probe"), filepath.Join(stage, "probe-moved")
	if err := os.Mkdir(from, 0o700); err != nil {
		return err
	}
	if err := moveDiscard(from, to); err != nil {
		return err
	}
	return os.Remove(to)
}

func (s *Space) publishDiscard(candidate *Space) error {
	stage := s.discardDir()
	if err := writeFileAtomic(filepath.Join(stage, "pending"), []byte("discard\n")); err != nil {
		s.retireDiscard()
		return errDiscardStage
	}
	discardedStep("pending")
	for _, step := range []struct{ from, to, name string }{
		{s.state(), filepath.Join(stage, "old-state"), "saved-state"},
		{s.Root, filepath.Join(stage, "old-copy"), "saved-copy"},
		{candidate.Root, s.Root, "placed-copy"},
		{candidate.state(), s.state(), "placed-state"},
	} {
		if err := moveDiscard(step.from, step.to); err != nil {
			if err := s.recoverDiscard(); err != nil {
				return err
			}
			return errDiscardStage
		}
		discardedStep(step.name)
	}
	if err := writeFileAtomic(filepath.Join(stage, "committed"), []byte("discarded\n")); err != nil {
		if err := s.recoverDiscard(); err != nil {
			return err
		}
		return errDiscardStage
	}
	discardedStep("committed")
	return nil
}

// recoverDiscard runs under the space lock before its record is read. A
// failure keeps the backups and refuses the load; it never guesses that a
// missing live record means the workspace can be recreated.
func (s *Space) recoverDiscard() error {
	stage := s.discardDir()
	if _, err := os.Lstat(stage); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return ErrDiscardRecovery
	}
	pending, err := discardMarker(stage, "pending", "discard\n")
	if err != nil {
		return ErrDiscardRecovery
	}
	committed, err := discardMarker(stage, "committed", "discarded\n")
	if err != nil || (!pending && (committed || exists(filepath.Join(stage, "old-copy")) || exists(filepath.Join(stage, "old-state")))) {
		// A missing marker with originals aside is not an abandoned
		// preparation. Keep them: their presence proves publication began.
		return ErrDiscardRecovery
	}
	if pending && !committed {
		for _, pair := range [][2]string{
			{filepath.Join(stage, "old-copy"), s.Root},
			{filepath.Join(stage, "old-state"), s.state()},
		} {
			if _, err := os.Lstat(pair[0]); errors.Is(err, fs.ErrNotExist) {
				continue
			} else if err != nil {
				return ErrDiscardRecovery
			}
			// Only a candidate can occupy this live name while its original
			// is aside. Restore the working files before their record.
			if err := removeAll(pair[1]); err != nil {
				return ErrDiscardRecovery
			}
			if err := moveDiscard(pair[0], pair[1]); err != nil {
				return ErrDiscardRecovery
			}
		}
	}
	s.retireDiscard()
	return nil
}

func discardMarker(dir, name, want string) (bool, error) {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil || string(b) != want {
		return false, ErrDiscardRecovery
	}
	return true, nil
}

// retireDiscard never turns a completed reset into a failure because a
// backup cannot be removed. A committed marker remains if it cannot yet be
// moved aside; otherwise SweepRemoved owns anything removal leaves.
func (s *Space) retireDiscard() {
	if !exists(s.discardDir()) {
		return
	}
	aside, err := newAside(s)
	if err != nil {
		return
	}
	_ = moveDiscard(s.discardDir(), filepath.Join(aside, "discard"))
	doneAside(s.Workdir, aside)
}
