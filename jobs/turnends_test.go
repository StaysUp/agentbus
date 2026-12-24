package jobs

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// endsRig is a queue, a record and the sweep's walk (TurnEnds) on a test
// clock whose wall time can be set apart from its elapsed time.
type endsRig struct {
	t    *testing.T
	dir  string
	q    *queue.Queue
	st   *store.Store
	ends *TurnEnds

	mu   sync.Mutex
	wall time.Time
	up   time.Duration
}

func newEndsRig(t *testing.T) *endsRig {
	r := &endsRig{t: t, dir: t.TempDir(), wall: time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)}
	r.open()
	t.Cleanup(r.close)
	return r
}

func (r *endsRig) open() {
	r.t.Helper()
	var err error
	if r.q, err = openQueue(filepath.Join(r.dir, "jobs.db"), func() time.Time { w, _ := r.now(); return w }, "own_0123456789abcdef"); err != nil {
		r.t.Fatal(err)
	}
	if r.st, err = store.Open(filepath.Join(r.dir, "events.db")); err != nil {
		r.t.Fatal(err)
	}
	r.ends = &TurnEnds{}
}

func (r *endsRig) close() { r.q.Close(); r.st.Close() }

func (r *endsRig) now() (time.Time, time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.wall, r.up
}

// pass lets d go by; set moves the wall clock alone, as a correction does.
func (r *endsRig) pass(d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.wall, r.up = r.wall.Add(d), r.up+d
}

func (r *endsRig) set(d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.wall = r.wall.Add(d)
}

func (r *endsRig) create() queue.Job {
	r.t.Helper()
	j, _, err := r.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Folder: "/x", Prompt: "hi"}, queue.Links{})
	if err != nil {
		r.t.Fatal(err)
	}
	return j
}

func (r *endsRig) cancel(j queue.Job) {
	r.t.Helper()
	if _, err := r.q.Cancel(queue.DefaultTeam, j.ID); err != nil {
		r.t.Fatal(err)
	}
}

// end is a turn that ends now with no finisher: a cancel.
func (r *endsRig) end() queue.Job {
	r.t.Helper()
	j := r.create()
	r.cancel(j)
	return j
}

func (r *endsRig) tick(rec appender, limit int) (int, error) {
	seq, err := r.q.LastEnd()
	if err != nil {
		return 0, err
	}
	wall, up := r.now()
	return r.ends.record(r.q, rec, seq, wall, up, limit)
}

// recorded is the turns whose turn.ended is in the record, in its order.
func (r *endsRig) recorded() []string {
	r.t.Helper()
	recs, err := r.st.After(0, store.Filter{Only: true, Kinds: []string{string(event.TurnEnded)}}, 1000)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, rec := range recs {
		var e event.Event
		if err := json.Unmarshal(rec.Data, &e); err != nil {
			r.t.Fatal(err)
		}
		out = append(out, e.Turn)
	}
	return out
}

func (r *endsRig) want(when string, jobs ...queue.Job) {
	r.t.Helper()
	var want []string
	for _, j := range jobs {
		want = append(want, j.Turn)
	}
	if got := r.recorded(); !slices.Equal(got, want) {
		r.t.Fatalf("%s: recorded %v, want %v", when, got, want)
	}
}

func (r *endsRig) mustTick() {
	r.t.Helper()
	if _, err := r.tick(r.st, 200); err != nil {
		r.t.Fatal(err)
	}
}

// A turn ended just before the wall clock was set back an hour has a time
// still to come. It, and a turn ended after it, wait their grace period and
// not the hour, to the nanosecond, with no later end to push them along.
func TestTurnEndsClockSetBackInGrace(t *testing.T) {
	r := newEndsRig(t)
	first := r.end()
	r.mustTick()
	r.pass(time.Second)
	r.set(-time.Hour)
	later := r.end()
	r.mustTick()
	r.pass(TurnEndedGrace - time.Second - 1)
	r.mustTick()
	r.want("a nanosecond before the first's grace is over")
	r.pass(1)
	r.mustTick()
	r.want("as the first's grace ends", first)
	r.pass(time.Second - 1)
	r.mustTick()
	r.want("a nanosecond before the later's grace is over", first)
	r.pass(1)
	r.mustTick()
	r.want("as the later's grace ends", first, later)
	r.pass(2 * time.Hour)
	r.mustTick()
	r.want("once the wall clock caught up", first, later)
}

// The walk is in memory: after a restart the ends before the correction wait
// one grace period from the first tick, and those recorded are not again.
func TestTurnEndsClockSetBackAndRestart(t *testing.T) {
	r := newEndsRig(t)
	done := r.end()
	r.pass(TurnEndedGrace)
	r.mustTick()
	held := r.end()
	r.mustTick()
	r.set(-time.Hour)
	r.pass(TurnEndedGrace - 1)
	r.close()
	r.open()
	r.mustTick()
	r.want("at the first tick after the restart", done)
	r.pass(TurnEndedGrace - 1)
	r.mustTick()
	r.want("a nanosecond before the grace after the restart", done)
	r.pass(1)
	r.mustTick()
	r.want("a grace period after the restart", done, held)
}

// Ends at one wall time, a clock set back twice, and a page smaller than
// what is due: every end is recorded once, in the order of end numbers.
func TestTurnEndsPagesInEndOrder(t *testing.T) {
	r := newEndsRig(t)
	var all []queue.Job
	for range 2 {
		all = append(all, r.end(), r.end(), r.end())
		r.mustTick()
		r.set(-time.Hour)
	}
	all = append(all, r.end())
	r.mustTick()
	r.pass(TurnEndedGrace)
	for i := range all {
		if n, err := r.tick(r.st, 1); err != nil || n != 1 {
			t.Fatalf("page %d stored %d, %v", i, n, err)
		}
		r.want("page", all[:i+1]...)
	}
	if n, err := r.tick(r.st, 1); err != nil || n != 0 {
		t.Fatalf("after the last page: %d, %v", n, err)
	}
}

// failAppender fails the append numbered at.
type failAppender struct {
	appender
	n, at int
}

func (f *failAppender) AppendOnce(e event.Event) (bool, error) {
	if f.n++; f.n == f.at {
		return false, errors.New("disk full")
	}
	return f.appender.AppendOnce(e)
}

// A failed write skips nothing, and the finisher's own turn.ended is not
// written twice.
func TestTurnEndsFailedWriteAndFinisher(t *testing.T) {
	r := newEndsRig(t)
	a, b, c := r.end(), r.end(), r.end()
	r.mustTick()
	r.set(-time.Hour)
	r.pass(TurnEndedGrace)
	if n, err := r.tick(&failAppender{appender: r.st, at: 2}, 200); err == nil || n != 1 {
		t.Fatalf("a failed write: %d, %v", n, err)
	}
	r.want("after the failed write", a)
	ended, err := r.q.Get(queue.DefaultTeam, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := recordTurnEnded(r.st, ended, ended.Result, queue.TurnState(ended.State), ended.Reason, endedAt(ended)); err != nil || !ok {
		t.Fatalf("the finisher's write: %v, %v", ok, err)
	}
	r.mustTick()
	r.want("after the next tick", a, b, c)
}

// Record reads the last end number before the clock. A job that ends between
// the two is not taken for one known since then: it keeps all its grace.
func TestTurnEndsReadsTheNumberFirst(t *testing.T) {
	r := newEndsRig(t)
	r.set(time.Hour) // the queue's clock runs an hour ahead of the walk's
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	between := func() {}
	r.ends.Now = func() time.Time { between(); return now }
	record := func() {
		t.Helper()
		if _, err := r.ends.Record(r.q, r.st, 200); err != nil {
			t.Fatal(err)
		}
	}
	first := r.end()
	var second queue.Job
	between = func() { second = r.end() }
	record()
	between = func() {}
	now = now.Add(time.Second)
	record()
	now = now.Add(TurnEndedGrace - time.Second)
	record()
	r.want("a grace period after the first tick", first)
	now = now.Add(time.Second)
	record()
	r.want("a grace period after the second", first, second)
}

// Turns end while the walk runs, jobs before them end and are dropped, and the
// wall clock is set back between them:
// each is recorded once, in order, and none before its grace period.
func TestTurnEndsWhileTurnsEnd(t *testing.T) {
	r := newEndsRig(t)
	const total = 30
	var all []queue.Job
	for range total {
		all = append(all, r.create())
	}
	before := make([]time.Duration, total)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i, j := range all {
			if i%10 == 5 {
				r.set(-time.Hour)
			}
			// A job dropped once ended gives the turn its end number too.
			home, _, err := r.q.Create(queue.DefaultTeam, queue.KindHome, "", queue.Spec{Harness: "claude", Folder: "/x", Prompt: "hi"}, queue.Links{})
			if err == nil {
				_, err = r.q.Cancel(queue.DefaultTeam, home.ID)
			}
			if err == nil {
				err = r.q.DropHome(queue.DefaultTeam, home.ID)
			}
			if err != nil {
				t.Error(err)
				return
			}
			_, before[i] = r.now()
			if _, err := r.q.Cancel(queue.DefaultTeam, j.ID); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	seen := map[string]time.Duration{}
	for ending := true; len(seen) < total; {
		select {
		case <-done:
			if ending = false; t.Failed() {
				return
			}
		default:
		}
		r.pass(500 * time.Millisecond)
		n, err := r.tick(r.st, 7)
		if err != nil {
			t.Fatal(err)
		}
		_, up := r.now()
		for _, turn := range r.recorded() {
			if _, ok := seen[turn]; !ok {
				seen[turn] = up
			}
		}
		if !ending && n == 0 && up > time.Hour {
			t.Fatalf("%d of %d turns recorded an hour after the last ended", len(seen), total)
		}
	}
	<-done
	r.want("once all are due", all...)
	for i, j := range all {
		if waited := seen[j.Turn] - before[i]; waited < TurnEndedGrace {
			t.Errorf("turn %d recorded %v after it ended, inside its grace period", i, waited)
		}
	}
}

// hookRecord runs during once, inside the first append: after a pass has
// read what is due, and before it returns.
type hookRecord struct {
	Appender
	during func()
}

func (h *hookRecord) AppendOnce(e event.Event) (bool, error) {
	if during := h.during; during != nil {
		h.during = nil
		during()
	}
	return h.Appender.AppendOnce(e)
}

// A turn asked and canceled while a tick writes what is due may not be in
// that write. Its end waits for the next tick, which writes the ask first,
// also when the write takes longer than the grace period, and when the wall
// clock is set back during it, so that the end's time is long past.
func TestTurnEndedWhileDueIsWrittenWaitsForItsAsk(t *testing.T) {
	for _, c := range []struct {
		name          string
		before, after time.Duration // how the clock moves before the turn ends, and after
	}{
		{name: "slow write", after: TurnEndedGrace + time.Second},
		{name: "clock set back", before: -time.Hour},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newEndsRig(t)
			r.ends.Now = func() time.Time { wall, _ := r.now(); return wall }
			r.create() // its turn.asked is what the first tick writes
			var j queue.Job
			rec := &hookRecord{Appender: r.st, during: func() {
				r.set(c.before)
				j = r.end()
				r.set(c.after)
			}}
			tick := func() {
				t.Helper()
				if _, err := RecordDueAndEnds(r.q, rec, nil, r.ends, 200); err != nil {
					t.Fatal(err)
				}
			}
			tick()
			r.want("in the tick that did not write its ask")
			tick()
			r.set(2 * time.Hour)
			tick()
			r.want("once its grace is over", j)
			recs, err := r.st.After(0, store.Filter{Only: true, Kinds: []string{string(event.TurnAsked), string(event.TurnEnded)}}, 100)
			if err != nil {
				t.Fatal(err)
			}
			var order []event.Kind
			for _, rec := range recs {
				var e event.Event
				if err := json.Unmarshal(rec.Data, &e); err != nil {
					t.Fatal(err)
				}
				if e.Turn == j.Turn {
					order = append(order, e.Kind)
				}
			}
			if want := []event.Kind{event.TurnAsked, event.TurnEnded}; !slices.Equal(order, want) {
				t.Fatalf("the turn's events are %v, want %v", order, want)
			}
		})
	}
}

// temp is a job of a kind that is dropped once read, ended now.
func (r *endsRig) temp(kind string) queue.Job {
	r.t.Helper()
	j, _, err := r.q.Create(queue.DefaultTeam, kind, "", queue.Spec{Harness: "claude", Folder: "/x", Prompt: "hi"}, queue.Links{})
	if err != nil {
		r.t.Fatal(err)
	}
	r.cancel(j)
	return r.job(j)
}

func (r *endsRig) job(j queue.Job) queue.Job {
	r.t.Helper()
	got, err := r.q.Get(queue.DefaultTeam, j.ID)
	if err != nil {
		r.t.Fatal(err)
	}
	return got
}

func (r *endsRig) drop(j queue.Job) {
	r.t.Helper()
	drop := map[string]func(team, id string) error{queue.KindHome: r.q.DropHome, queue.KindPreview: r.q.DropPreview, queue.KindProcesses: r.q.DropProcesses}[j.Kind]
	if err := drop(queue.DefaultTeam, j.ID); err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.q.Get(queue.DefaultTeam, j.ID); !errors.Is(err, queue.ErrNotFound) {
		r.t.Fatalf("%s job after its drop: %v", j.Kind, err)
	}
}

// A dropped job's end number is given again, to a turn too. The turn keeps
// all its own grace period, whatever the walk knew of the number before.
func TestTurnEndsNumberGivenAgain(t *testing.T) {
	for _, kind := range []string{queue.KindHome, queue.KindPreview, queue.KindProcesses} {
		for _, c := range []struct {
			name    string
			known   time.Duration // how long the walk knew the number before the drop
			set     time.Duration // the clock's correction, at the drop
			restart bool
		}{
			{name: "in its grace", known: TurnEndedGrace - time.Second},
			{name: "past its grace", known: TurnEndedGrace},
			{name: "clock set back", known: TurnEndedGrace, set: -time.Hour},
			{name: "restart", known: TurnEndedGrace, set: -time.Hour, restart: true},
		} {
			t.Run(kind+", "+c.name, func(t *testing.T) {
				r := newEndsRig(t)
				first := r.end()
				gone := r.temp(kind)
				r.mustTick()
				r.pass(c.known)
				r.mustTick()
				r.drop(gone)
				r.set(c.set)
				if c.restart {
					r.close()
					r.open()
				}
				j := r.job(r.end())
				if j.EndSeq != gone.EndSeq {
					t.Fatalf("the turn's end number is %d, want the dropped job's, %d", j.EndSeq, gone.EndSeq)
				}
				r.mustTick()
				r.pass(TurnEndedGrace - 1)
				r.mustTick()
				if got := r.recorded(); slices.Contains(got, j.Turn) {
					t.Fatalf("recorded a nanosecond before its grace is over: %v", got)
				}
				r.pass(1)
				r.mustTick()
				r.want("as its grace ends", first, j)
			})
		}
	}
}
