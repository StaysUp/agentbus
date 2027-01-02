package replay

import (
	"bytes"
	gocontext "context"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/settings"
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

// startsGate is a source whose TurnStarts waits: until the context its reads
// are bound to ends (held), or, with whole, until release, whatever the
// context (a read that ends whole after its call was left).
type startsGate struct {
	*fakeSource
	entered chan struct{}
	release chan struct{}
	whole   bool
	held    atomic.Bool
}

func (g *startsGate) WithContext(ctx gocontext.Context) Source { return startsView{g, ctx} }

func (g *startsGate) TurnStarts(session string) ([]Start, error) {
	return startsOf(g.fakeSource, session)
}

func (g *startsGate) TurnPrompts(session string, turns []string) (map[string]string, error) {
	return promptsOf(g.fakeSource, turns), nil
}

type startsView struct {
	*startsGate
	ctx gocontext.Context
}

func (v startsView) TurnStarts(session string) ([]Start, error) {
	if v.held.CompareAndSwap(false, true) {
		v.entered <- struct{}{}
		if v.whole {
			<-v.release
		} else {
			select {
			case <-v.ctx.Done():
				return nil, v.ctx.Err()
			case <-v.release:
			}
		}
	}
	return startsOf(v.fakeSource, session)
}

// startsOf and promptsOf read a fakeSource as a Starts source does.
func startsOf(f *fakeSource, session string) ([]Start, error) {
	turns, _ := f.SessionTurns(session)
	var out []Start
	for _, t := range turns {
		out = append(out, Start{Turn: t, Keys: PromptKeys(f.turns[t].prompt)})
	}
	return out, nil
}

func promptsOf(f *fakeSource, turns []string) map[string]string {
	out := map[string]string{}
	for _, t := range turns {
		if ft, ok := f.turns[t]; ok {
			out[t] = ft.prompt
		}
	}
	return out
}

// longHistory is a Claude session of ten turns over a budget of 12,000
// tokens, with turn t11 started on it, and the request t11's first call
// sends.
func longHistory(t *testing.T) (*fakeSource, float64, string) {
	t.Helper()
	_, src := claudeSession.runSrc(t, 10, 12000)
	src.addTurn("t11", turnPrompt(11), "t10")
	return src, float64(12000) / float64(settings.ModelWindow(claudeSession.model)), claudeSession.first(11, turnPrompt(11))
}

// A build stopped while it reads the session's turns keeps nothing (#1036):
// the stop comes out as an error, never as a history found to hold no turn,
// so the next call of the turn builds again and sends the history within its
// budget, the same as a build that was never stopped.
func TestAStoppedBuildKeepsNothing(t *testing.T) {
	src, share, req := longHistory(t)
	g := &startsGate{fakeSource: src, entered: make(chan struct{}, 1), release: make(chan struct{})}
	r := New(g)
	r.SetBudget(func() float64 { return share })
	ctx, leave := gocontext.WithCancel(gocontext.Background())
	done := make(chan gateway.Rewrite, 1)
	go func() { done <- r.RewriteContext(ctx, "s", "t11", []byte(req), allBetas) }()
	testwait.Recv(t, "the build reads the session's turns", g.entered)
	leave()
	if rw := testwait.Recv(t, "the call", done); !rw.Left {
		t.Fatalf("the call whose agent left was answered: %+v", rw)
	}
	testwait.Until(t, "the build ended", func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return len(r.flights) == 0
	})
	again := r.RewriteContext(gocontext.Background(), "s", "t11", []byte(req), allBetas)
	want := New(src)
	want.SetBudget(func() float64 { return share })
	w := want.Rewrite("s", "t11", []byte(req), allBetas)
	if w.Body == nil || !slices.ContainsFunc(w.Events, func(e event.Event) bool { return e.Kind == event.HistoryShortened }) {
		t.Fatal("the history is not over the budget: the test proves nothing")
	}
	if !bytes.Equal(again.Body, w.Body) {
		t.Fatalf("the call after the stopped build sent another history (%d bytes, want %d)", len(again.Body), len(w.Body))
	}
}

// A build that ends whole after the turn's attempt ended (Forget) keeps
// nothing (#1036): an entry it put back would stay for good.
func TestABuildAfterForgetKeepsNothing(t *testing.T) {
	src, share, req := longHistory(t)
	g := &startsGate{fakeSource: src, entered: make(chan struct{}, 1), release: make(chan struct{}), whole: true}
	r := New(g)
	r.SetBudget(func() float64 { return share })
	done := make(chan gateway.Rewrite, 1)
	go func() { done <- r.RewriteContext(gocontext.Background(), "s", "t11", []byte(req), allBetas) }()
	testwait.Recv(t, "the build reads the session's turns", g.entered)
	r.Forget("s", "t11")
	close(g.release)
	testwait.Recv(t, "the call", done)
	testwait.Until(t, "the build ended", func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return len(r.flights) == 0
	})
	r.mu.Lock()
	defer r.mu.Unlock()
	if n := len(r.fits) + len(r.steps) + len(r.hists); n != 0 {
		t.Fatalf("%d entries of the forgotten turn stay (fits %d, steps %d, hists %d)", n, len(r.fits), len(r.steps), len(r.hists))
	}
}
