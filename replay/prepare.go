package replay

// A model call the agent leaves while it is prepared (#1036). The gateway
// hands RewriteContext the call's context, which ends when the agent closes
// its connection: the preparing stops, and with it the reads of control that
// a runner's source makes for it (Bound). The history of a turn is fitted
// once, whatever calls of the turn wait for it (fitted, fly).

import (
	// As gocontext: the package's tests have a context of their own.
	gocontext "context"

	"github.com/staysup/agentbus/gateway"
)

// Bound is a Source whose reads a context can stop: the runner's reader of
// control (runner/history.go), whose reads wait for control to answer.
type Bound interface {
	// WithContext is the Source with its reads stopped once ctx ends.
	WithContext(ctx gocontext.Context) Source
}

// RewriteContext is Rewrite for a call whose agent may leave: ctx ends when
// it does. Its preparing then stops, and what it took goes back (the notes);
// Left says so, and nothing else of the answer stands.
func (r *Replayer) RewriteContext(ctx gocontext.Context, session, turn string, data []byte, betas gateway.Betas) gateway.Rewrite {
	rw := r.reading(ctx).Rewrite(session, turn, data, betas)
	if ctx.Err() != nil && rw.Refuse != nil {
		// Refused because it stopped, or while it did: the agent reads no
		// refusal, and the call is the agent's that left.
		return gateway.Rewrite{Left: true}
	}
	return rw
}

// reading is r with its reads stopped once ctx ends: the same state, and a
// source bound to ctx where the source can be.
func (r *Replayer) reading(ctx gocontext.Context) *Replayer {
	src := r.src
	if b, ok := src.(Bound); ok {
		src = b.WithContext(ctx)
	}
	return &Replayer{src: src, f: r.f, ctx: ctx, state: r.state}
}

// context is what ends r's reads: never, for a Replayer made by New.
func (r *Replayer) context() gocontext.Context {
	if r.ctx == nil {
		return gocontext.Background()
	}
	return r.ctx
}

// flight is one build of a turn's fitted history, and the calls that wait
// for it. It runs on its own, under a context of its own, and stops once no
// call waits for it any more: a call whose agent left stops waiting, and the
// build goes on for the calls still waiting.
//
// The reads of control the build makes are the build's own (reads): each
// call that waited for it to its end adds them to its own count (wait), so
// every such call shows them, whichever call started the build. A call that
// leaves first, or whose turn's attempt ended, adds nothing, and changes
// nothing for the others (#1033).
type flight struct {
	done    chan struct{}
	cancel  gocontext.CancelFunc
	waiters int // under state.mu
	err     error
	reads   gateway.Meter
}

// fly starts build for hd's history, with r's state. Called with r.mu held;
// the caller then counts itself among the waiters. What the build made is
// kept by keptWhole's rule alone. The build's context is its own, and
// carries its own count of reads (flight.reads), none of a call's.
func (r *Replayer) fly(hd *held, build func(rr *Replayer) (*fitting, error)) *flight {
	f := &flight{done: make(chan struct{})}
	ctx, cancel := gocontext.WithCancel(gateway.WithMeter(gocontext.Background(), &f.reads))
	f.cancel = cancel
	hd.flight = f
	rr := r.reading(ctx)
	go func() {
		got, err := build(rr)
		r.mu.Lock()
		if err == nil && ctx.Err() != nil {
			err = ctx.Err()
		}
		keptWhole(hd, f, got, err)
		if hd.flight == f {
			hd.flight = nil
		}
		f.err = err
		r.mu.Unlock()
		cancel()
		close(f.done)
	}()
	return f
}

// wait waits for f's build, hd's, or for r's call to be left. The last
// waiter to leave stops the build, and a call that comes after starts one
// again.
func (f *flight) wait(r *Replayer, hd *held) error {
	select {
	case <-f.done:
		// The build's reads, for this call too: it waited for them. Not for
		// a call whose turn's attempt ended meanwhile (Forget): the build is
		// then no longer its turn's.
		r.mu.Lock()
		ended := hd.ended
		r.mu.Unlock()
		if m := gateway.MeterOf(r.context()); m != nil && !ended {
			m.Add(f.reads.Reads())
		}
		return f.err
	case <-r.context().Done():
		r.mu.Lock()
		f.waiters--
		if f.waiters == 0 {
			f.cancel()
			if hd.flight == f {
				hd.flight = nil
			}
		}
		r.mu.Unlock()
		return r.context().Err()
	}
}
