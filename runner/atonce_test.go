package runner

import "testing"

// A machine's default is half its CPUs, at least 2 and at most 8: 2, 6 and 32
// CPUs give 2, 3 and 8. One that counts none gets the least. The runner
// reports it with its own CPUs.
func TestDefaultTurnsAtOnce(t *testing.T) {
	for _, c := range []struct{ cpus, want int }{{2, 2}, {6, 3}, {32, 8}, {0, 2}, {1, 2}, {10, 5}, {16, 8}} {
		if got := DefaultTurnsAtOnce(c.cpus); got != c.want {
			t.Errorf("%d CPUs: %d, want %d", c.cpus, got, c.want)
		}
	}
	if inv := MachineInventory(); inv.Turns.Total != DefaultTurnsAtOnce(inv.CPUs) || inv.CPUs < 1 {
		t.Fatalf("the machine's inventory: %+v", inv)
	}
}
