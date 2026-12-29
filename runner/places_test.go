package runner

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/testwait"
)

// slotWorld is a machine's state folder whose slot 1 an earlier runner
// process recorded a turn in (t_1 of session s1, attempt att_1), unsent
// while control was away, and the runner process of slot 0 that takes the
// machine's jobs now, with control.
type slotWorld struct {
	state string
	old   Slot
	oldSt *store.Store // open while the earlier process holds its slot
	ctl   *fakeControl
	r     *Runner
	waits chan string // the flush's waits, by the log line's session
}

func newSlotWorld(t *testing.T, oldSettled func(string, string) bool) (*slotWorld, *Runner) {
	t.Helper()
	w := &slotWorld{state: t.TempDir(), ctl: &fakeControl{events: map[string]bool{}}, waits: make(chan string, 16)}
	w.old = SlotOf(w.state, 1)
	var err error
	if w.oldSt, err = storeAt(w.old); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { w.oldSt.Close() })
	// The earlier process: control was away while it recorded the turn.
	away := (&outboxWorld{st: w.oldSt, outbox: w.old.Outbox(), finishes: w.old.Finishes()}).runner(t, http.NotFoundHandler(), oldSettled)
	away.cfg.Hold = &Hold{State: w.state, Slot: w.old}
	at := ownAttempt(away)
	away.registerAttempt(at)
	if why := away.openOutbox(at); why != "" {
		t.Fatal(why)
	}
	for _, id := range []string{"call-1", "call-2"} {
		if _, _, err := w.oldSt.Append(event.Event{ID: id, Kind: event.ModelResponded, Exchange: "x-" + id, Time: time.Now().UTC(), Session: "s1", Turn: "t_1"}); err != nil {
			t.Fatal(err)
		}
	}
	at.forward(context.Background(), "s1", false)
	away.unregisterAttempt(at)
	// The runner of slot 0.
	own := SlotOf(w.state, 0)
	st, err := storeAt(own)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w.r = (&outboxWorld{st: st, outbox: own.Outbox(), finishes: own.Finishes()}).runner(t, w.ctl, nil)
	w.r.cfg.Hold = &Hold{State: w.state, Slot: own}
	w.r.cfg.Logf = func(f string, a ...any) {
		if strings.HasPrefix(f, "outbox.flush_waits") {
			select {
			case w.waits <- "waits":
			default:
			}
		}
		t.Logf(f, a...)
	}
	// Each wait between tries is no wait: the test moves the world.
	w.r.clock = func(time.Duration) <-chan time.Time {
		c := make(chan time.Time, 1)
		c <- time.Now()
		return c
	}
	// The earlier process again, now with control, for a test that has it
	// send what it holds.
	owner := (&outboxWorld{st: w.oldSt, outbox: w.old.Outbox(), finishes: w.old.Finishes()}).runner(t, w.ctl, oldSettled)
	owner.cfg.Hold = &Hold{State: w.state, Slot: w.old}
	return w, owner
}

func storeAt(s Slot) (*store.Store, error) {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return nil, err
	}
	return store.Open(s.Record())
}

func (w *slotWorld) got() int {
	w.ctl.mu.Lock()
	defer w.ctl.mu.Unlock()
	return len(w.ctl.events)
}

// nextTurn is the attempt of session s1's next turn on the runner of slot 0.
func (w *slotWorld) nextTurn() *attempt {
	at := &attempt{r: w.r, session: "s1", cancel: make(chan struct{}), stale: make(chan struct{})}
	at.job = queue.Job{ID: "job_2", Kind: queue.KindTurn, Turn: "t_2", Session: "s1"}
	at.a.ID, at.a.Number = "att_2", 1
	return at
}

// What a runner process left in its slot is sent by the runner that takes
// the machine's jobs, once no process holds that slot, and never while one
// does: that one may still be sending it. Once nothing is left there, the
// slot is free again for the next runner process (issue 880).
func TestDrainSendsWhatAFreeSlotHolds(t *testing.T) {
	w, _ := newSlotWorld(t, nil)
	w.r.drainAll(context.Background())
	if n := w.got(); n != 0 {
		t.Fatalf("control got %d calls of a slot another process still holds", n)
	}
	w.oldSt.Close() // the earlier process is gone
	w.r.drainAll(context.Background())
	if n := w.got(); n != 2 {
		t.Fatalf("control got %d of the 2 calls left in the free slot", n)
	}
	if leftIn(w.old.Outbox()) {
		t.Fatal("the free slot's outbox still holds the sent attempt")
	}
	if w.old.held() || len(w.r.adoptedPlaces()) != 0 {
		t.Fatal("the slot is still held once nothing is left in it")
	}
}

// A session's next turn waits, before it reads its history from control,
// for what the runner process that ran the session's last turn still holds
// of it in its own slot: until that process has sent it. Its entry stays
// while a call of that turn is still being recorded (unsettled), and says
// when control took all there was (Took): no more is waited for.
func TestFlushWaitsForTheSlotThatHoldsTheSessionsLastTurn(t *testing.T) {
	unsettled := func(string, string) bool { return false }
	w, owner := newSlotWorld(t, unsettled)
	flushed := make(chan bool, 1)
	go func() { flushed <- w.r.flushSession(context.Background(), "s1", w.nextTurn()) }()
	testwait.Recv(t, "the flush to wait for the slot's owner", w.waits)
	select {
	case ok := <-flushed:
		t.Fatalf("the flush ended (%v) before the slot's owner sent the session's last turn", ok)
	default:
	}
	if n := w.got(); n != 0 {
		t.Fatalf("control got %d calls the flush sent from a slot another process holds", n)
	}
	owner.drainOutbox(context.Background())
	if !testwait.Recv(t, "the flush to end", flushed) {
		t.Fatal("the flush did not take the owner's send as control holding the turn")
	}
	if n := w.got(); n != 2 {
		t.Fatalf("control holds %d of the turn's 2 calls when the next turn reads its history", n)
	}
	if !leftIn(w.old.Outbox()) {
		t.Fatal("the entry of the unsettled turn left its outbox")
	}
}

// One left in a free slot is sent by the flush itself.
func TestFlushSendsWhatAFreeSlotHoldsOfTheSession(t *testing.T) {
	w, _ := newSlotWorld(t, nil)
	w.oldSt.Close()
	if !w.r.flushSession(context.Background(), "s1", w.nextTurn()) {
		t.Fatal("the flush did not send what the free slot held of the session")
	}
	if n := w.got(); n != 2 {
		t.Fatalf("control holds %d of the turn's 2 calls when the next turn reads its history", n)
	}
}

// What a turn uses is counted in its runner process's memory only (cacheUse,
// the meter): while another runner process of the machine holds a slot, it
// may run a turn with any cache or session, so the runner removes no cache
// and no log on its own. Once that slot is free, they go by their rules as
// before (issue 880).
func TestNoCacheOrLogGoesWhileAnotherSlotIsHeld(t *testing.T) {
	r, root := storageRunner(t)
	r.cfg.Caches = filepath.Join(root, "work", "caches")
	old := time.Now().Add(-31 * 24 * time.Hour)
	writeN(t, r.built(cacheKey), 5000)
	ageAll(t, old, filepath.Join(r.cfg.Caches, cacheKey))
	runLog := filepath.Join(root, "state", "logs", "runs", "s_quiet.log")
	writeN(t, runLog, 4000)
	ageAll(t, old, runLog)
	state := t.TempDir()
	r.cfg.Hold = &Hold{State: state, Slot: SlotOf(state, 0)}
	other, err := storeAt(SlotOf(state, 1))
	if err != nil {
		t.Fatal(err)
	}
	logs := r.oldLogs(filepath.Join(root, "state", "logs"))
	if len(logs) != 1 {
		t.Fatalf("logs %v, want the run log", logs)
	}
	cache := candidate{kind: queue.StorageCaches, why: whyIdle, cache: cacheKey}
	log := candidate{kind: queue.StorageLogs, why: whyAge, log: logs[0]}
	if _, ok := r.reclaimDisk(context.Background(), cache); ok || !isThere(r.built(cacheKey)) {
		t.Error("an idle cache went while another runner process holds a slot")
	}
	if _, ok := r.reclaimDisk(context.Background(), log); ok || !isThere(runLog) {
		t.Error("an old run log went while another runner process holds a slot")
	}
	other.Close()
	if _, ok := r.reclaimDisk(context.Background(), cache); !ok || isThere(r.built(cacheKey)) {
		t.Error("the idle cache stayed once no other process holds a slot")
	}
	if _, ok := r.reclaimDisk(context.Background(), log); !ok || isThere(runLog) {
		t.Error("the old run log stayed once no other process holds a slot")
	}
}
