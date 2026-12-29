package runner

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/staysup/agentbus/store"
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
	// The first lets the take lock go and keeps its record, as one that
	// finishes its turns does.
	h1.Close()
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
