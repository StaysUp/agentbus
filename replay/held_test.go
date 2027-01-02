package replay

// heldOf is (session, turn)'s held value, or nil: for tests.
func (r *Replayer) heldOf(session, turn string) *held {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.held[[2]string{session, turn}]
}

// fitOf is (session, turn)'s fitted history, or nil.
func (r *Replayer) fitOf(session, turn string) *history {
	r.mu.Lock()
	defer r.mu.Unlock()
	if h := r.held[[2]string{session, turn}]; h != nil {
		return h.fit
	}
	return nil
}

// flightOf is (session, turn)'s build under way, or nil. Called with r.mu
// held.
func (r *Replayer) flightOf(session, turn string) *flight {
	if h := r.held[[2]string{session, turn}]; h != nil {
		return h.flight
	}
	return nil
}

// heldCount is how many turns have a held value.
func (r *Replayer) heldCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.held)
}

// fillHeld fills the memo with closed turns' values, each with a fitted,
// carried history and an identity, past hold's own bound.
func (r *Replayer) fillHeld(src *fakeSource, n int) {
	for i := 0; i < n; i++ {
		id := "c" + string(rune('a'+i%26)) + string(rune('a'+(i/26)%26)) + string(rune('a'+i/676))
		src.turns[id] = fakeTurn{prompt: "p", closed: true}
		r.mu.Lock()
		r.held[[2]string{"s", id}] = &held{carried: true, fit: &history{}, main: "closed", mainKnown: true}
		r.mu.Unlock()
	}
}
