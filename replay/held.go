package replay

import "github.com/staysup/agentbus/event"

// held is what the replayer keeps for one attempt of a turn: one value, made
// when the attempt first needs it (hold) and ended by Forget. A plan
// (BaseFor), a build of the turn's history (fly) and a call that waits for
// that build (fitted) each hold the value, never the key: a call takes it once,
// as it comes in (Rewrite), to the vendor's answer (replied). Whatever writes to
// an ended one keeps nothing, and a later attempt of the same turn gets a new
// one. Its fields are read and written under state.mu.
type held struct {
	ended bool
	// readers counts initial reads while this value is only in starting.
	readers int
	// base is the history BaseFor built for the turn: the one of baseFrom,
	// the turn it goes on from. fit1 builds on it, and reads nothing again.
	base     *history
	baseFrom string
	// fit is the history the turn's requests carry, fitted to the budget once
	// (fitted); after that it only loses what a request's betas do not cover
	// (sameModel), and never gets it back. steps is the step the budget took,
	// recorded by the first call that carries it.
	fit   *history
	steps []event.Event
	// flight is the one build of fit the turn's calls wait for, while it runs.
	flight *flight
	// main is the turn's main-thread system identity, once known.
	main      string
	mainKnown bool
	// carried: a request of the turn went on with the history in front.
	carried bool
	// placed: notes a 2xx gave whose context.added the store may not hold
	// yet.
	placed []event.Added
}

func (r *Replayer) callTurn(session, turn string) (turnInfo, *held, error) {
	key := [2]string{session, turn}
	r.mu.Lock()
	if hd := r.held[key]; hd != nil {
		r.mu.Unlock()
		ti, err := r.turnFor(session, turn, hd)
		return ti, hd, err
	}
	hd := r.starting[key]
	if hd == nil {
		hd = &held{}
		r.starting[key] = hd
	}
	hd.readers++
	r.mu.Unlock()

	ti, err := r.turnFor(session, turn, hd)
	r.mu.Lock()
	defer r.mu.Unlock()
	if err == nil && ti.found {
		if hd.ended {
			return turnInfo{}, nil, errUnread
		}
		r.hold(session, turn)
	} else if r.starting[key] == hd {
		hd.readers--
		if hd.readers == 0 {
			delete(r.starting, key)
		}
	}
	return ti, hd, err
}

// hold is (session, turn)'s held value, made if the turn has none. Called
// with r.mu held. Past memoMax, those of closed turns go first: a running
// turn's requests must keep the bytes its first one carried.
func (r *Replayer) hold(session, turn string) *held {
	k := [2]string{session, turn}
	if h := r.held[k]; h != nil {
		return h
	}
	if len(r.held) >= memoMax {
		for c, h := range r.held {
			if closed, err := r.src.TurnClosed(c[0], c[1]); err == nil && closed {
				r.end(c, h)
			}
		}
	}
	h := r.starting[k]
	if h == nil {
		h = &held{}
	} else {
		delete(r.starting, k)
	}
	r.held[k] = h
	return h
}

// end ends h, (session, turn) k's held value: it keeps nothing from now on,
// and its build stops. Called with r.mu held.
func (r *Replayer) end(k [2]string, h *held) {
	h.ended = true
	if h.flight != nil {
		h.flight.cancel()
		h.flight = nil
	}
	if r.held[k] == h {
		delete(r.held, k)
	}
}

// Forget ends what the replayer keeps of (session, turn) once its attempt is
// over (held): its plan, its fitted history, a build of it still under way,
// its main-thread identity and its notes. A write that comes after keeps
// nothing.
func (r *Replayer) Forget(session, turn string) {
	k := [2]string{session, turn}
	r.mu.Lock()
	defer r.mu.Unlock()
	if h := r.held[k]; h != nil {
		r.end(k, h)
	}
	if hd := r.starting[k]; hd != nil {
		hd.ended = true
		delete(r.starting, k)
	}
	delete(r.turns, k)
}
