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
type flight struct {
	done    chan struct{}
	cancel  gocontext.CancelFunc
	waiters int // under state.mu
	err     error
}

// fly starts build for the turn k's history, with r's state. Called with
// r.mu held; the caller then counts itself among the waiters. What the
// build made is kept by keptWhole's rule alone. The build keeps the values
// of the context of the call that started it, not its end: its reads count
// for that call (gateway.Meter), and it stops only once no call waits.
func (r *Replayer) fly(k [2]string, build func(rr *Replayer) (*fitting, error)) *flight {
	ctx, cancel := gocontext.WithCancel(gocontext.WithoutCancel(r.context()))
	f := &flight{done: make(chan struct{}), cancel: cancel}
	r.flights[k] = f
	rr := r.reading(ctx)
	go func() {
		got, err := build(rr)
		r.mu.Lock()
		rr.keptWhole(k, f, got, err, ctx.Err() != nil)
		if r.flights[k] == f {
			delete(r.flights, k)
		}
		f.err = err
		if err == nil && ctx.Err() != nil {
			f.err = ctx.Err()
		}
		r.mu.Unlock()
		cancel()
		close(f.done)
	}()
	return f
}

// wait waits for f's build, or for r's call to be left. The last waiter to
// leave stops the build, and a call that comes after starts one again.
func (f *flight) wait(r *Replayer) error {
	select {
	case <-f.done:
		return f.err
	case <-r.context().Done():
		r.mu.Lock()
		f.waiters--
		if f.waiters == 0 {
			f.cancel()
			for k, g := range r.flights {
				if g == f {
					delete(r.flights, k)
				}
			}
		}
		r.mu.Unlock()
		return r.context().Err()
	}
}
