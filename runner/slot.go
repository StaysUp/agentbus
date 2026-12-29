package runner

// What one runner process holds of its machine, and what each holds of its
// own (issue 880). The machine's part is one process's at a time: taking
// jobs, under the take lock (TakeLock, runner.lock in the state folder). A
// process's own part is its slot: its record, its outbox and its kept ends,
// and its turns' temp folders, which only it may write. The state folder is
// slot 0, so a machine's first runner keeps today's paths; slot n is in
// slots/<n>. A slot is held while its record's lock is (store.Open).
//
// So a runner that is replaced need not hold the machine until its longest
// turn ends: it lets the take lock go once it takes no more jobs, and the
// next runner starts at once, in a slot of its own, while the old one's
// turns end in its slot. That is nginx's binary upgrade: the new workers
// take the new connections, the old ones finish theirs and leave.

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/staysup/agentbus/store"
)

// TakeLock is the take lock's file in the state folder: the one process
// that takes jobs holds it.
const TakeLock = "runner.lock"

// The files of a slot, in its folder.
const (
	slotsDir     = "slots"
	recordFile   = "events.db"
	OutboxDir    = "outbox"   // Config.Outbox
	FinishesDir  = "finishes" // Config.Finishes
	takeLockWait = time.Second
)

// Slot is one runner process's own part of its machine's state folder.
type Slot struct {
	N   int
	Dir string
}

// SlotOf is slot n of the state folder state.
func SlotOf(state string, n int) Slot {
	if n == 0 {
		return Slot{Dir: state}
	}
	return Slot{N: n, Dir: filepath.Join(state, slotsDir, strconv.Itoa(n))}
}

// Record is the slot's record, Outbox and Finishes its folders.
func (s Slot) Record() string   { return filepath.Join(s.Dir, recordFile) }
func (s Slot) Outbox() string   { return filepath.Join(s.Dir, OutboxDir) }
func (s Slot) Finishes() string { return filepath.Join(s.Dir, FinishesDir) }

// held says another open file holds the slot's record.
func (s Slot) held() bool { return Locked(s.Record() + ".lock") }

// SlotsIn lists the slots of the state folder state: 0, then each numbered
// folder in slots/, in order.
func SlotsIn(state string) []Slot {
	out := []Slot{SlotOf(state, 0)}
	es, _ := os.ReadDir(filepath.Join(state, slotsDir))
	var ns []int
	for _, e := range es {
		if n, err := strconv.Atoi(e.Name()); err == nil && n > 0 && e.IsDir() && strconv.Itoa(n) == e.Name() {
			ns = append(ns, n)
		}
	}
	slices.Sort(ns)
	for _, n := range ns {
		out = append(out, SlotOf(state, n))
	}
	return out
}

// Locked says another open file holds the lock at path. It takes the lock
// for a moment to find out, so whoever takes it for good tries for a moment
// (store.Open, TakeMachine).
func Locked(path string) bool {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return false
	}
	defer f.Close()
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return true
	}
	// Released before the close, not by it: a child another goroutine forks
	// meanwhile holds a copy of the file until it execs, and would keep the
	// lock taken here.
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}

// TakeHeld says a runner process takes jobs for the machine whose state
// folder is state.
func TakeHeld(state string) bool { return Locked(filepath.Join(state, TakeLock)) }

// lockFile takes the lock at path, trying for wait while another holds it.
// Nil when it could not.
func lockFile(path string, wait time.Duration) *os.File {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil
	}
	for start := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
			return f
		}
		if time.Since(start) > wait {
			f.Close()
			return nil
		}
	}
}

// unlock lets the lock of f go, before its close (Locked).
func unlock(f *os.File) {
	if f != nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}
}

// Hold is what one runner process holds: the take lock, while it takes jobs,
// and its slot, whose record is open.
type Hold struct {
	State string
	Slot  Slot
	take  *os.File
}

// TakeMachine takes the machine whose state folder is state for this
// process: the take lock, and the lowest slot no process holds, whose record
// it opens. It answers store.ErrInUse while another process takes the
// machine's jobs.
func TakeMachine(state string) (*Hold, *store.Store, error) {
	take := lockFile(filepath.Join(state, TakeLock), takeLockWait)
	if take == nil {
		return nil, nil, store.ErrInUse
	}
	h := &Hold{State: state, take: take}
	for n := 0; ; n++ {
		s := SlotOf(state, n)
		if s.held() {
			continue
		}
		if err := os.MkdirAll(s.Dir, 0o700); err != nil {
			h.Close()
			return nil, nil, err
		}
		st, err := store.Open(s.Record())
		if errors.Is(err, store.ErrInUse) {
			continue // taken in the moment between: another tool's
		}
		if err != nil {
			h.Close()
			return nil, nil, err
		}
		h.Slot = s
		return h, st, nil
	}
}

// Close lets go of what the process still holds but its record, which its
// store closes.
func (h *Hold) Close() {
	if h != nil {
		unlock(h.take)
		h.take = nil
	}
}
