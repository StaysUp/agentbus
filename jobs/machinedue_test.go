package jobs

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

const machineHash = "hash-of-the-token"

// machineEvents are the record's runner.enrolled, runner.gone and runner.back,
// each as one line. None names a session or a token's hash; a runner's gone and
// back take turns, a gone first.
func machineEvents(t *testing.T, st *store.Store) []string {
	t.Helper()
	recs, err := st.After(0, store.Filter{}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	last := map[string]event.Kind{}
	for _, r := range recs {
		var e event.Event
		if err := json.Unmarshal(r.Data, &e); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(r.Data), machineHash) {
			t.Errorf("%s carries the token's hash: %s", e.Kind, r.Data)
		}
		switch e.Kind {
		case event.RunnerGone, event.RunnerBack:
			if e.Runner == "" || e.Session != "" {
				t.Errorf("%s: %s", e.Kind, r.Data)
			}
			if was := last[e.Runner]; was == e.Kind || (was == "" && e.Kind == event.RunnerBack) {
				t.Errorf("%s of %s after %q", e.Kind, e.Runner, was)
			}
			last[e.Runner] = e.Kind
			out = append(out, string(e.Kind)+" "+e.Runner)
		case event.RunnerEnrolled:
			out = append(out, string(e.Kind)+" "+e.Runner)
		}
	}
	return out
}

// A machine that joins is told once. A runner is gone once per absence and back once per return,
// after it, however often it asks, when a pass runs between them; with none
// between, the latest absence and return are told, a gone and a back still
// taking turns. One that never named its machine is neither. A stop of
// control between a change and its event loses none, and a control just
// started finds nobody gone.
func TestMachineFactsAreRecordedOnce(t *testing.T) {
	var mu sync.Mutex
	at := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)
	now := func() time.Time { mu.Lock(); defer mu.Unlock(); return at }
	move := func(d time.Duration) { mu.Lock(); at = at.Add(d); mu.Unlock() }
	path := filepath.Join(t.TempDir(), "jobs.db")
	open := func() *queue.Queue {
		q, err := openQueue(path, now, "own_0123456789abcdef")
		if err != nil {
			t.Fatal(err)
		}
		return q
	}
	q := open()
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close(); st.Close() })
	var want []string
	record := func(step string, more ...string) {
		t.Helper()
		if _, err := RecordDue(q, st, nil); err != nil {
			t.Fatal(err)
		}
		// Facts of one statement, such as two runners found gone at once,
		// are in the order of their rows: compared as a set.
		got := machineEvents(t, st)
		if len(got) != len(want)+len(more) || !slices.Equal(got[:len(want)], want) {
			t.Fatalf("%s: the record holds\n%s\nwant\n%s\nthen %q", step, strings.Join(got, "\n"), strings.Join(want, "\n"), more)
		}
		added := slices.Clone(got[len(want):])
		slices.Sort(added)
		more = slices.Clone(more)
		slices.Sort(more)
		if !slices.Equal(added, more) {
			t.Fatalf("%s: added %q, want %q", step, added, more)
		}
		want = got
	}
	box, err := q.Join(queue.DefaultTeam, queue.Join{Name: "box", TokenHash: machineHash, Caps: queue.Capabilities{Machine: "con_00000000000000aa"}})
	if err == nil {
		err = q.RunnerSeen(box.ID) // it runs, so it can go away
	}
	if err != nil {
		t.Fatal(err)
	}
	// Control stops before it writes any of it, and starts again.
	q.Close()
	q = open()
	record("the join", "runner.enrolled con_00000000000000aa")
	record("again")

	one, err := q.RegisterRunner(queue.DefaultTeam, "one", nil, "hash-1", &queue.Capabilities{Machine: "con_0000000000000001"})
	if err != nil {
		t.Fatal(err)
	}
	two, err := q.RegisterRunner(queue.DefaultTeam, "two", nil, "hash-2", &queue.Capabilities{Machine: "con_0000000000000002"})
	if err != nil {
		t.Fatal(err)
	}
	unnamed, err := q.RegisterRunner(queue.DefaultTeam, "unnamed", nil, "hash-3", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Control just started: nobody quiet for a minute is gone yet.
	move(50 * time.Second)
	if gone, err := q.MarkGone(); err != nil || len(gone) != 0 {
		t.Fatalf("gone at start: %v %v", gone, err)
	}
	move(70 * time.Second)
	if err := q.RunnerSeen(two.ID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := q.MarkGone(); err != nil {
			t.Fatal(err)
		}
	}
	record("one quiet", "runner.gone con_0000000000000001", "runner.gone con_00000000000000aa")
	for range 3 {
		for _, id := range []string{one.ID, two.ID, unnamed.ID} {
			if err := q.RunnerSeen(id); err != nil {
				t.Fatal(err)
			}
		}
	}
	record("one asks again", "runner.back con_0000000000000001")

	seen := func(ids ...string) {
		t.Helper()
		for _, id := range ids {
			if err := q.RunnerSeen(id); err != nil {
				t.Fatal(err)
			}
		}
	}
	gone := func() {
		t.Helper()
		move(2 * time.Minute)
		if _, err := q.MarkGone(); err != nil {
			t.Fatal(err)
		}
	}
	const m1, m2 = "con_0000000000000001", "con_0000000000000002"
	all := []string{"runner.gone " + m1, "runner.gone " + m2, "runner.back " + m1, "runner.back " + m2}

	// Both flap, with a pass after each round, and control stops between a
	// change and its event: each absence and each return is told.
	for range 2 {
		gone()
		q.Close()
		q = open()
		seen(one.ID, two.ID, one.ID)
		record("a round with a pass", all...)
	}
	// Two rounds with no pass between: the latest absence and return.
	for range 2 {
		gone()
		seen(one.ID, two.ID, one.ID)
	}
	record("two rounds, no pass between", all...)
	// The absence told, its return not, and another round: that return,
	// never a second gone in a row.
	gone()
	record("gone", all[:2]...)
	seen(one.ID, two.ID)
	gone()
	seen(one.ID, two.ID)
	record("the return of a round untold", all[2:]...)
	// An absence and its return untold, and gone again: the latest absence,
	// never a back before its gone.
	gone()
	seen(one.ID, two.ID)
	gone()
	record("gone again before a pass", all[:2]...)
	seen(one.ID, two.ID)
	record("back", all[2:]...)
}
