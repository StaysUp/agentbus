package replay

import (
	gocontext "context"
	"testing"

	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/testwait"
)

// meteredGate is a gateSource whose every read of a call's context counts
// as one read of 100 bytes on the Meter its reads' context carries, as the
// runner's reader of control counts them (runner/history.go).
type meteredGate struct{ *gateSource }

func (m meteredGate) WithContext(ctx gocontext.Context) Source {
	return meteredView{gateView{m.gateSource, ctx}}
}

type meteredView struct{ gateView }

// WithContext binds the reads again, still metered, as the runner's view
// does (runner.historyIn).
func (v meteredView) WithContext(ctx gocontext.Context) Source {
	return meteredView{gateView{v.gateSource, ctx}}
}

func (v meteredView) CallContext(x string, full bool) (cc store.CallContext, ok bool, err error) {
	cc, ok, err = v.gateView.CallContext(x, full)
	if err == nil {
		if m := gateway.MeterOf(v.ctx); m != nil {
			m.Read(100)
		}
	}
	return cc, ok, err
}

// The reads of a turn's history belong to its build (#1033), and every call
// that waited for the build shows them, whichever call started it: here
// another call of the turn starts it and the turn's first call on its own
// line waits on. That other call is answered too, or leaves: either way the
// waiting call's Meter holds every read the build made.
func TestEveryCallThatWaitedForABuildShowsItsReads(t *testing.T) {
	for _, leaves := range []bool{false, true} {
		name := map[bool]string{false: "the call that started it answered", true: "the call that started it left"}[leaves]
		t.Run(name, func(t *testing.T) {
			src, _ := twoTurns(t)
			g := &gateSource{fakeSource: src, gate: make(chan struct{}), entered: make(chan struct{}, 8)}
			r := New(meteredGate{g})
			call := func(ctx gocontext.Context) (<-chan gateway.Rewrite, *gateway.Meter) {
				m := &gateway.Meter{}
				out := make(chan gateway.Rewrite, 1)
				go func() {
					out <- r.RewriteContext(gateway.WithMeter(ctx, m), "s", "t2", []byte(t2First("which word?")), allBetas)
				}()
				return out, m
			}
			other, leaveOther := gocontext.WithCancel(gocontext.Background())
			defer leaveOther()
			otherDone, otherMeter := call(other)
			testwait.Recv(t, "the build reads", g.entered)
			firstDone, firstMeter := call(gocontext.Background())
			testwait.Until(t, "both calls wait for the build", func() bool {
				r.mu.Lock()
				defer r.mu.Unlock()
				f := r.flightOf("s", "t2")
				return f != nil && f.waiters == 2
			})
			if leaves {
				leaveOther()
				if rw := testwait.Recv(t, "the other call", otherDone); !rw.Left {
					t.Fatalf("the call whose agent left was answered: %+v", rw)
				}
			}
			// The build's later reads go through.
			go func() {
				for range g.entered {
				}
			}()
			close(g.gate)
			if rw := testwait.Recv(t, "the first call", firstDone); rw.Refuse != nil || rw.Body == nil {
				t.Fatalf("the first call got no history: %+v", rw)
			}
			reads, bytes := firstMeter.Reads()
			if reads < 1 || bytes != 100*reads {
				t.Fatalf("the waiting call shows %d reads of %d bytes, want the build's", reads, bytes)
			}
			if !leaves {
				testwait.Recv(t, "the other call", otherDone)
				if o, ob := otherMeter.Reads(); o != reads || ob != bytes {
					t.Fatalf("the two calls that waited for one build show %d and %d reads", o, reads)
				}
			}
		})
	}
}

// A call whose turn's attempt ended (Forget) while it waited for the build
// adds none of its reads: the build is no longer its turn's (#1033).
func TestACallWhoseAttemptEndedAddsNoReads(t *testing.T) {
	src, _ := twoTurns(t)
	g := &gateSource{fakeSource: src, gate: make(chan struct{}), entered: make(chan struct{}, 8)}
	r := New(arrivedGate{g})
	m := &gateway.Meter{}
	done := make(chan gateway.Rewrite, 1)
	go func() {
		done <- r.RewriteContext(gateway.WithMeter(gocontext.Background(), m), "s", "t2", []byte(t2First("which word?")), allBetas)
	}()
	testwait.Recv(t, "the build reads", g.entered)
	go func() {
		for range g.entered {
		}
	}()
	// The build has read already: its own count holds that read.
	testwait.Until(t, "the build counted its read", func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		f := r.flightOf("s", "t2")
		n, _ := f.reads.Reads()
		return n == 1
	})
	r.Forget("s", "t2")
	close(g.gate)
	testwait.Recv(t, "the call", done)
	if reads, bytes := m.Reads(); reads != 0 || bytes != 0 {
		t.Fatalf("a call whose attempt ended shows %d reads of %d bytes, want none", reads, bytes)
	}
}

// arrivedGate is a gateSource whose read counts on its Meter as it arrives,
// before it waits: a read whose bytes came while the rest is still held.
type arrivedGate struct{ *gateSource }

func (a arrivedGate) WithContext(ctx gocontext.Context) Source {
	return arrivedView{gateView{a.gateSource, ctx}}
}

type arrivedView struct{ gateView }

func (v arrivedView) WithContext(ctx gocontext.Context) Source {
	return arrivedView{gateView{v.gateSource, ctx}}
}

func (v arrivedView) CallContext(x string, full bool) (store.CallContext, bool, error) {
	if m := gateway.MeterOf(v.ctx); m != nil {
		m.Read(100)
	}
	return v.gateView.CallContext(x, full)
}
