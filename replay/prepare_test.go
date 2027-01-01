package replay

import (
	gocontext "context"
	"sync/atomic"
	"testing"

	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/testwait"
)

// gateSource holds every read of a call until gate is closed, or the
// context its reads are bound to ends (Bound), and counts the builds of
// turn t1's history.
type gateSource struct {
	*fakeSource
	gate    chan struct{}
	entered chan struct{}
	builds  atomic.Int32
	stopped atomic.Int32 // reads that ended with their context
}

func (g *gateSource) TurnCalls(session, turn string) ([]store.Call, error) {
	if turn == "t1" {
		g.builds.Add(1)
	}
	return g.fakeSource.TurnCalls(session, turn)
}

func (g *gateSource) WithContext(ctx gocontext.Context) Source { return gateView{g, ctx} }

type gateView struct {
	*gateSource
	ctx gocontext.Context
}

func (v gateView) CallContext(x string, full bool) (store.CallContext, bool, error) {
	v.entered <- struct{}{}
	select {
	case <-v.gate:
		return v.fakeSource.CallContext(x, full)
	case <-v.ctx.Done():
		v.stopped.Add(1)
		return store.CallContext{}, false, v.ctx.Err()
	}
}

// Two calls of one turn that need its history before it is built make one
// build: the second waits for the first's, and gets it although the first
// call's agent left meanwhile. Once every call waiting has left, the build
// stops, reads included (#1036).
func TestCallsOfATurnShareOneBuild(t *testing.T) {
	src, _ := twoTurns(t)
	g := &gateSource{fakeSource: src, gate: make(chan struct{}), entered: make(chan struct{}, 8)}
	r := New(g)
	call := func(ctx gocontext.Context) <-chan gateway.Rewrite {
		out := make(chan gateway.Rewrite, 1)
		go func() { out <- r.RewriteContext(ctx, "s", "t2", []byte(t2First("which word?")), allBetas) }()
		return out
	}
	waiting := func(n int) {
		testwait.Until(t, "calls waiting for the build", func() bool {
			r.mu.Lock()
			defer r.mu.Unlock()
			f := r.flights[[2]string{"s", "t2"}]
			return f != nil && f.waiters == n
		})
	}

	first, leaveFirst := gocontext.WithCancel(gocontext.Background())
	firstDone := call(first)
	testwait.Recv(t, "the build reads", g.entered)
	second, leaveSecond := gocontext.WithCancel(gocontext.Background())
	defer leaveSecond()
	secondDone := call(second)
	waiting(2)
	leaveFirst()
	if rw := testwait.Recv(t, "the first call", firstDone); !rw.Left {
		t.Fatalf("the call whose agent left was answered: %+v", rw)
	}
	waiting(1)
	close(g.gate)
	rw := testwait.Recv(t, "the second call", secondDone)
	if rw.Refuse != nil || rw.Body == nil {
		t.Fatalf("the second call got no history: %+v", rw.Events)
	}
	if n := g.builds.Load(); n != 1 {
		t.Fatalf("the turn's history was built %d times, want once", n)
	}
	if g.stopped.Load() != 0 {
		t.Fatal("the build stopped while a call still waited for it")
	}

	// Every call left: the build stops, and its read with it.
	src2, _ := twoTurns(t)
	g2 := &gateSource{fakeSource: src2, gate: make(chan struct{}), entered: make(chan struct{}, 8)}
	r = New(g2)
	only, leaveOnly := gocontext.WithCancel(gocontext.Background())
	onlyDone := call(only)
	testwait.Recv(t, "the build reads", g2.entered)
	leaveOnly()
	if rw := testwait.Recv(t, "the call", onlyDone); !rw.Left {
		t.Fatalf("the call whose agent left was answered: %+v", rw)
	}
	testwait.Until(t, "the build's read stopped", func() bool { return g2.stopped.Load() == 1 })
	close(g2.gate)
}
