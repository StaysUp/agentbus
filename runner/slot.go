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
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/staysup/agentbus/store"
)

// TakeLock is the take lock's file in the state folder: the one process
// that takes jobs holds it. ReportLock is the report lock's: the one process
// that sends the machine's report to control holds it (Hold.Hand).
const (
	TakeLock   = "runner.lock"
	ReportLock = "report.lock"
)

// The files of a slot, in its folder.
const (
	slotsDir    = "slots"
	recordFile  = "events.db"
	OutboxDir   = "outbox"   // Config.Outbox
	FinishesDir = "finishes" // Config.Finishes
	handedFile  = "handed"
	// takeTries is how many times the take lock is tried, takePace apart:
	// another process's look at it (Locked) holds it for a moment only.
	takeTries = 50
	takePace  = 20 * time.Millisecond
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

// handed says the process that holds the slot handed the machine over: it
// takes no more jobs. A runner of a release before 0.7.8 never says so, so
// the next runner waits for it to leave, as before.
func (s Slot) handed() bool {
	b, err := os.ReadFile(filepath.Join(s.Dir, handedFile))
	return err == nil && string(b) == handedMark
}

// markHanded says so, for the slot's process, and clearHanded takes back
// what a process before it in the slot said: the file is written over,
// never removed (the runner removes on its own only through reclaimDisk).
func (s Slot) markHanded() error  { return s.writeHanded(handedMark) }
func (s Slot) clearHanded() error { return s.writeHanded("") }

func (s Slot) writeHanded(mark string) error {
	return os.WriteFile(filepath.Join(s.Dir, handedFile), []byte(mark), 0o600)
}

// handedMark is what the handed file holds while its slot's process has
// handed the machine over.
const handedMark = "handed\n"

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

// Taken says no next runner may start on the machine whose state folder is
// state: a runner process takes its jobs, or holds a slot it did not hand
// over, as one of a release before 0.7.8 does until it leaves.
func Taken(state string) bool { return TakeHeld(state) || slotKept(state) }

// slotKept says a process holds a slot of state it did not hand over.
func slotKept(state string) bool {
	return slices.ContainsFunc(SlotsIn(state), func(s Slot) bool { return s.held() && !s.handed() })
}

// lockFile takes the lock at path, tried takeTries times while another
// holds it: a count of tries, never a span of time, ends the wait. Nil when
// it could not.
func lockFile(path string) *os.File {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil
	}
	for try := 1; ; try++ {
		if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
			return f
		}
		if try >= takeTries {
			f.Close()
			return nil
		}
		sleep(context.Background(), takePace)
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
// the report lock, while it reports the machine to control, and its slot,
// whose record is open.
type Hold struct {
	State string
	Slot  Slot
	mu    sync.Mutex
	take  *os.File
	rep   *os.File
}

// TakeMachine takes the machine whose state folder is state for this
// process: the take lock, and the lowest slot no process holds, whose record
// it opens, and then the report lock, which a runner that handed the machine
// over lets go once it sees this one (Hold.Succeeded). It answers
// store.ErrInUse while another process takes the machine's jobs: one that
// holds the take lock, or a slot it did not hand over.
func TakeMachine(state string) (*Hold, *store.Store, error) {
	take := lockFile(filepath.Join(state, TakeLock))
	if take == nil {
		return nil, nil, store.ErrInUse
	}
	h := &Hold{State: state, take: take}
	if slotKept(state) {
		h.Close()
		return nil, nil, store.ErrInUse
	}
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
		// What a process before this one in the slot said is not this one's.
		if err := s.clearHanded(); err != nil {
			st.Close()
			h.Close()
			return nil, nil, err
		}
		h.Slot = s
		// Waits for the runner that handed over, if any, to stop reporting:
		// it does once it sees the take lock held (Succeeded).
		if h.rep, err = waitLock(filepath.Join(state, ReportLock)); err != nil {
			st.Close()
			h.Close()
			return nil, nil, err
		}
		return h, st, nil
	}
}

// waitLock takes the lock at path, waiting for as long as another holds it.
func waitLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, syscall.EINTR) {
			f.Close()
			return nil, err
		}
	}
}

// Hand hands the machine over: the slot says the process takes no more
// jobs, and the take lock goes, so the next runner may start. The process
// keeps its slot, for its turns, and the report lock, so the machine's
// report stays its own until the next runner has started.
func (h *Hold) Hand() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.take == nil {
		return nil
	}
	if err := h.Slot.markHanded(); err != nil {
		return err
	}
	unlock(h.take)
	h.take = nil
	return nil
}

// Succeeded says, once the machine was handed over, that the next runner
// took it.
func (h *Hold) Succeeded() bool {
	h.mu.Lock()
	handed := h.take == nil
	h.mu.Unlock()
	return handed && TakeHeld(h.State)
}

// Quit lets the report lock go: the next runner reports from now on.
func (h *Hold) Quit() {
	h.mu.Lock()
	defer h.mu.Unlock()
	unlock(h.rep)
	h.rep = nil
}

// Close lets go of what the process still holds but its record, which its
// store closes.
func (h *Hold) Close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	unlock(h.take)
	unlock(h.rep)
	h.take, h.rep = nil, nil
}
