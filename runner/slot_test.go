package runner

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/testwait"
)

// One process at a time takes the machine, in the lowest slot no process
// holds: the state folder itself while it is free, so a machine's first
// runner keeps today's paths, and slots/<n> while a runner before it still
// holds its slot's record (issue 880).
func TestTakeMachinePicksTheLowestFreeSlot(t *testing.T) {
	state := t.TempDir()
	h1, st1, err := TakeMachine(state)
	if err != nil {
		t.Fatal(err)
	}
	if h1.Slot.N != 0 || h1.Slot.Record() != filepath.Join(state, "events.db") || h1.Slot.Outbox() != filepath.Join(state, "outbox") {
		t.Fatalf("the first runner took slot %d at %s", h1.Slot.N, h1.Slot.Record())
	}
	if _, _, err := TakeMachine(state); !errors.Is(err, store.ErrInUse) {
		t.Fatalf("a second runner took the machine while the first takes its jobs: %v", err)
	}
	// The first hands the machine over and keeps its record, as one that
	// finishes its turns does, and lets the next one report.
	if err := h1.Hand(); err != nil {
		t.Fatal(err)
	}
	h1.Quit()
	h2, st2, err := TakeMachine(state)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(state, "slots", "1", "events.db"); h2.Slot.N != 1 || h2.Slot.Record() != want {
		t.Fatalf("the next runner took slot %d at %s, want 1 at %s", h2.Slot.N, h2.Slot.Record(), want)
	}
	if got := SlotsIn(state); len(got) != 2 || got[1].Dir != h2.Slot.Dir {
		t.Fatalf("the slots read %+v", got)
	}
	h2.Close()
	st2.Close()
	st1.Close()
	h3, st3, err := TakeMachine(state)
	if err != nil {
		t.Fatal(err)
	}
	defer st3.Close()
	defer h3.Close()
	if h3.Slot.N != 0 {
		t.Fatalf("with every slot free the runner took slot %d, want 0", h3.Slot.N)
	}
}

// A runner that holds its slot and never handed the machine over still takes
// its jobs, as a runner of a release before 0.7.8 does, which knows nothing
// of the take lock: the next one does not start beside it. One that handed
// it over keeps reporting until the next one took the take lock, and that
// one waits for its report lock before it reports.
func TestTakeMachineWaitsForAHandOver(t *testing.T) {
	state := t.TempDir()
	old, err := store.Open(filepath.Join(state, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := TakeMachine(state); !errors.Is(err, store.ErrInUse) {
		t.Fatalf("a runner started beside one that did not hand the machine over: %v", err)
	}
	// up asks this before it starts a runner: it would start one that leaves
	// at once, again and again, until an older release's runner has left.
	if TakeHeld(state) || !Taken(state) {
		t.Fatalf("beside a runner of an older release: TakeHeld %v, Taken %v; want false, true", TakeHeld(state), Taken(state))
	}
	old.Close()
	h1, st1, err := TakeMachine(state)
	if err != nil {
		t.Fatal(err)
	}
	defer st1.Close()
	if err := h1.Hand(); err != nil {
		t.Fatal(err)
	}
	if h1.Succeeded() || Taken(state) {
		t.Fatal("a machine handed over reads taken before the next runner started")
	}
	type took struct {
		h   *Hold
		st  *store.Store
		err error
	}
	next := make(chan took, 1)
	go func() {
		h, st, err := TakeMachine(state)
		next <- took{h, st, err}
	}()
	testwait.Until(t, "the next runner to take the take lock", h1.Succeeded)
	select {
	case got := <-next:
		t.Fatalf("the next runner started while the one before it still reports: %v", got.err)
	default:
	}
	h1.Quit()
	got := testwait.Recv(t, "the next runner to start", next)
	if got.err != nil || got.h.Slot.N != 1 {
		t.Fatalf("the next runner: slot %v, %v; want slot 1", got.h, got.err)
	}
	got.h.Close()
	got.st.Close()
}
