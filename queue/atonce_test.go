package queue

import (
	"errors"
	"testing"
)

// cpuRunner enrolls a runner whose machine reported cpus, and the default
// its runner works out from them (runner.DefaultTurnsAtOnce).
func cpuRunner(t *testing.T, q *Queue, cpus int) Runner {
	t.Helper()
	r, err := q.RegisterRunner(DefaultTeam, "r", nil, HashToken(NewID("tok_")),
		&Capabilities{Wall: testWall(), Inventory: inventoryOf(cpus), Machine: NewID("con_")})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// delegatedTakes takes delegated turns until a take finds none, and says how
// many it took.
func delegatedTakes(t *testing.T, q *Queue, r Runner) int {
	t.Helper()
	n := 0
	for {
		if _, ok := takeLane(t, q, r, LaneDelegated); !ok {
			return n
		}
		n++
	}
}

// inventoryOf is the inventory a runner on a machine of cpus reports.
func inventoryOf(cpus int) *Inventory {
	return &Inventory{Turns: Class{Total: min(max(cpus/2, 2), 8)}, FolderJobs: Class{Total: FolderCapacity}, CPUs: cpus}
}

// A take stops at the machine's own number, its default from its CPUs when
// nobody set one. A change on its row holds for the next take, with no
// restart; null returns it to the default. Turns past it wait, and none is
// refused: each is still queued.
func TestTakeStopsAtTheMachinesNumber(t *testing.T) {
	q, _ := open(t)
	r := cpuRunner(t, q, 6) // default 3
	if r.Capacity != 3 || r.CapacitySet {
		t.Fatalf("enrolled with capacity %d set %v, want the default 3", r.Capacity, r.CapacitySet)
	}
	var made []Job
	for range 10 {
		made = append(made, delegated(t, q))
	}
	if n := delegatedTakes(t, q, r); n != 3 {
		t.Fatalf("took %d at the default of 6 CPUs, want 3", n)
	}
	if got := setAtOnce(t, q, r, 5); got.Capacity != 5 || !got.CapacitySet {
		t.Fatalf("after setting 5: %+v", got)
	}
	if n := delegatedTakes(t, q, r); n != 2 {
		t.Fatalf("took %d more after raising to 5, want 2", n)
	}
	got, err := q.SetTurnsAtOnce(DefaultTeam, r.MachineID(), nil)
	if err != nil || got.Capacity != 3 || got.CapacitySet {
		t.Fatalf("back to the default: %+v %v", got, err)
	}
	if n := delegatedTakes(t, q, r); n != 0 {
		t.Fatalf("took %d past the default, want none", n)
	}
	waiting := 0
	for _, j := range made {
		if g, _ := q.Get(DefaultTeam, j.ID); g.State == "queued" {
			waiting++
		}
	}
	if waiting != 5 {
		t.Fatalf("%d delegated turns wait, want 5: none is refused", waiting)
	}
	for _, bad := range []int{0, 65, -1} {
		if _, err := q.SetTurnsAtOnce(DefaultTeam, r.MachineID(), &bad); !errors.Is(err, ErrBadState) {
			t.Errorf("set %d: %v, want ErrBadState", bad, err)
		}
	}
	n := 4
	if _, err := q.SetTurnsAtOnce(DefaultTeam, "run_nope", &n); !errors.Is(err, ErrNotFound) {
		t.Errorf("no such runner: %v", err)
	}
}

// A beat no longer changes the row: a value set there stays whatever the
// runner's beat or report says, its CPUs too.
func TestBeatDoesNotChangeTurnsAtOnce(t *testing.T) {
	q, _ := open(t)
	r := setAtOnce(t, q, cpuRunner(t, q, 32), 3)
	if _, err := q.RunnerBeat(r.ID, Beat{Generation: 1, Report: &Capabilities{Wall: testWall(),
		Inventory: &Inventory{Turns: Class{Total: 64}, FolderJobs: Class{Total: FolderCapacity}, CPUs: 64}}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := q.GetRunner(DefaultTeam, r.ID); got.Capacity != 3 || !got.CapacitySet {
		t.Fatalf("after a beat: %d set %v, want the 3 set on the row", got.Capacity, got.CapacitySet)
	}
	// The default follows the machine's own report.
	d := cpuRunner(t, q, 4)
	if _, err := q.RunnerBeat(d.ID, Beat{Generation: 1, Report: &Capabilities{Wall: testWall(), Inventory: inventoryOf(12)}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := q.GetRunner(DefaultTeam, d.ID); got.Capacity != 6 || got.CapacitySet {
		t.Fatalf("a default after a report of 12 CPUs: %d set %v, want 6", got.Capacity, got.CapacitySet)
	}
}

// Control's turns at once, with no person's value, is the default the
// runner reported, never a number control works out of its own from the
// report's CPUs (DESIGN_0_6_11 3.0). A runner that reports no default runs
// no delegated turn: control makes up none.
func TestTurnsAtOnceIsTheReportedDefault(t *testing.T) {
	q, _ := open(t)
	r, err := q.RegisterRunner(DefaultTeam, "r", nil, HashToken(NewID("tok_")),
		&Capabilities{Wall: testWall(), Inventory: &Inventory{Turns: Class{Total: 1}, FolderJobs: Class{Total: FolderCapacity}, CPUs: 64}})
	if err != nil {
		t.Fatal(err)
	}
	if r.Capacity != 1 || r.CapacitySet {
		t.Fatalf("enrolled: %d set %v, want the reported 1", r.Capacity, r.CapacitySet)
	}
	for range 3 {
		delegated(t, q)
	}
	if n := delegatedTakes(t, q, r); n != 1 {
		t.Fatalf("took %d, want the reported 1", n)
	}
	none := cpuRunner(t, q, 16)
	if _, err := q.RunnerBeat(none.ID, Beat{Generation: 1, Report: &Capabilities{Wall: testWall(),
		Inventory: &Inventory{FolderJobs: Class{Total: FolderCapacity}, CPUs: 16}}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := q.GetRunner(DefaultTeam, none.ID); got.Capacity != 0 || got.CapacitySet {
		t.Fatalf("no reported default: %d set %v, want 0", got.Capacity, got.CapacitySet)
	}
}

// A machine approved holds the default it reported.
func TestMachineApprovedLaterHoldsItsDefault(t *testing.T) {
	q, _ := open(t)
	l, err := q.StartLogin(DefaultTeam, "laptop", nil, HashToken("abr_x"), "BCDFGHJK",
		&Capabilities{Inventory: inventoryOf(32)})
	if err != nil {
		t.Fatal(err)
	}
	rn, err := q.ApproveLogin(DefaultTeam, l.ID, "BCDFGHJK")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := q.GetRunner(DefaultTeam, rn.ID)
	if rn.Capacity != 8 || got.Capacity != 8 || got.CapacitySet {
		t.Fatalf("approved later: %d (read back %d, set %v), want its default 8", rn.Capacity, got.Capacity, got.CapacitySet)
	}
}
