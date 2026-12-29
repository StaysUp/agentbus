package runner

// Where a runner's turns are recorded first: each runner process writes its
// own slot only (slot.go), its record, its outbox and its kept ends. What a
// process left in its slot when it went (stopped mid-turn, or with control
// away) is sent by the runner that takes the machine's jobs: it opens that
// slot's record once no process holds it, sends its kept ends and its
// outbox as it does its own, and lets it go once nothing is left there
// (adopt). What is in a slot another process still holds is that process's
// to send: a session's next turn waits for it (flushSession, awaitHeld).

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/staysup/agentbus/store"
)

// place is one slot's record, outbox and kept ends, as this runner sends
// them: its own, or one it adopted.
type place struct {
	slot     Slot
	store    *store.Store
	outbox   string
	finishes string
	// The adopted place's users (adopt): its kept ends being sent, and each
	// drain or flush that reads its record. Its record closes once it has
	// none and nothing is left in it.
	mu     sync.Mutex
	users  int
	closed bool
}

func (p *place) outboxPath(attemptID string) string {
	return filepath.Join(p.outbox, attemptID+".json")
}

func (p *place) keptPath(attemptID string) string {
	return filepath.Join(p.finishes, attemptID+".json")
}

// use marks a user of p, and says whether its record is still open.
func (p *place) use() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	p.users++
	return true
}

func (p *place) leave() {
	p.mu.Lock()
	p.users--
	p.mu.Unlock()
}

// own is the runner's own place: its slot's record, outbox and kept ends.
func (r *Runner) own() *place {
	r.placesMu.Lock()
	defer r.placesMu.Unlock()
	if r.ownPlace == nil {
		r.ownPlace = &place{store: r.cfg.Store, outbox: r.cfg.Outbox, finishes: r.cfg.Finishes}
		if r.cfg.Hold != nil {
			r.ownPlace.slot = r.cfg.Hold.Slot
		}
	}
	return r.ownPlace
}

// place is where the attempt is recorded: its runner's own, or, for an end
// or an outbox entry of an adopted slot, that slot's.
func (at *attempt) place() *place {
	if at.pl != nil {
		return at.pl
	}
	return at.r.own()
}

// leftIn says the folder dir holds an entry (a .json file).
func leftIn(dir string) bool {
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		if strings.HasSuffix(e.Name(), ".json") {
			return true
		}
	}
	return false
}

// otherSlots are the machine's slots but this runner's own; none for a
// runner with no Hold.
func (r *Runner) otherSlots() []Slot {
	if r.cfg.Hold == nil {
		return nil
	}
	var out []Slot
	for _, s := range SlotsIn(r.cfg.Hold.State) {
		if s.Dir != r.cfg.Hold.Slot.Dir {
			out = append(out, s)
		}
	}
	return out
}

// alone says no other runner process of the machine holds a slot: one this
// runner adopted is its own. A runner with no Hold is alone.
func (r *Runner) alone() bool {
	for _, s := range r.otherSlots() {
		if s.held() && !r.isAdopted(s) {
			return false
		}
	}
	return true
}

// adopt opens each slot no process holds that has something left in it,
// and sends its kept ends (sendKept); its outbox goes with the drain's
// passes and a session's flush (adopted). Only a runner that takes the
// machine's jobs adopts: one that retired sends what it holds already.
func (r *Runner) adopt() {
	if r.cfg.Hold == nil {
		return
	}
	r.adoptMu.Lock()
	defer r.adoptMu.Unlock()
	if r.retiring() { // read under adoptMu, which handOver takes
		return
	}
	for _, s := range r.otherSlots() {
		r.placesMu.Lock()
		_, have := r.adopted[s.Dir]
		r.placesMu.Unlock()
		if have || (!leftIn(s.Outbox()) && !leftIn(s.Finishes())) || s.held() {
			continue
		}
		st, err := store.Open(s.Record())
		if err != nil {
			continue // held in the moment between, or unreadable: the next pass
		}
		p := &place{slot: s, store: st, outbox: s.Outbox(), finishes: s.Finishes()}
		r.placesMu.Lock()
		if r.adopted == nil {
			r.adopted = map[string]*place{}
		}
		r.adopted[s.Dir] = p
		r.placesMu.Unlock()
		r.cfg.Logf("runner.slot_adopted slot=%d", s.N)
		r.sendKeptIn(r.adoptCtx(), &r.sends, p)
	}
}

// adopted are the places this runner adopted, each marked used (place.use):
// the caller leaves each.
func (r *Runner) adoptedPlaces() []*place {
	r.placesMu.Lock()
	defer r.placesMu.Unlock()
	var out []*place
	for _, p := range r.adopted {
		if p.use() {
			out = append(out, p)
		}
	}
	return out
}

// release closes an adopted place's record once nothing is left in it and
// no one uses it: the slot is free for the next runner process.
func (r *Runner) release(p *place) {
	r.placesMu.Lock()
	defer r.placesMu.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.users > 0 || leftIn(p.outbox) || leftIn(p.finishes) {
		return
	}
	p.closed = true
	_ = p.store.Close()
	delete(r.adopted, p.slot.Dir)
	r.cfg.Logf("runner.slot_released slot=%d", p.slot.N)
}

// adoptCtx is the context Run works under, for what adopt starts.
func (r *Runner) adoptCtx() context.Context {
	if r.runCtx == nil {
		return context.Background()
	}
	return r.runCtx
}

// readEntryFile reads the outbox entry at path, saying whether it could.
func readEntryFile(path string) (outboxEntry, bool) {
	b, err := os.ReadFile(path)
	var e outboxEntry
	id := strings.TrimSuffix(filepath.Base(path), ".json")
	if err != nil || json.Unmarshal(b, &e) != nil || e.Attempt != id {
		return e, false
	}
	return e, true
}

// awaitHeld waits until what slot s, which another runner process holds,
// keeps in its outbox of session has gone to control, by the one rule of a
// wait for control (await), each try one that made no call (pending): that
// process sends it as its outbox's drain does, and says on the entry when
// control last took all of it (Took). An
// entry gone, or taken since the flush began (since), is control's. One
// whose slot came free meanwhile is this runner's to send, from the slot it
// then adopts (flushSession). It says how the last wait ended.
func (r *Runner) awaitHeld(ctx context.Context, s Slot, session string, since time.Time, self *attempt) awaitEnd {
	es, err := os.ReadDir(s.Outbox())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return awaitUnusable
	}
	for _, d := range es {
		path := filepath.Join(s.Outbox(), d.Name())
		if e, ok := readEntryFile(path); !ok || e.Session != session {
			continue
		}
		said := false
		end := self.await(ctx, forSetup, func(context.Context) verdict {
			e, ok := readEntryFile(path)
			if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) || (ok && !e.Took.Before(since)) || !s.held() {
				return heard
			}
			if !said {
				said = true
				r.cfg.Logf("outbox.flush_waits job=%s session=%s slot=%d", self.job.ID, session, s.N)
			}
			return pending
		})
		if end != awaitHeard {
			return end
		}
	}
	return awaitHeard
}
