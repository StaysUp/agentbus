package replay

import (
	"bytes"
	gocontext "context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/notice"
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
			f := r.flightOf("s", "t2")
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
		return r.flightOf("s", "t11") == nil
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
		return r.flightOf("s", "t11") == nil
	})
	if n := r.heldCount(); n != 0 {
		t.Fatalf("%d turns' values stay after Forget", n)
	}
}

// turnsGate is a source whose first SessionTurns waits for release.
type turnsGate struct {
	*fakeSource
	entered, release chan struct{}
	once             atomic.Bool
}

func (g *turnsGate) SessionTurns(session string) ([]string, error) {
	if g.once.CompareAndSwap(false, true) {
		close(g.entered)
		<-g.release
	}
	return g.fakeSource.SessionTurns(session)
}

// A plan whose turn is forgotten while it reads the session's turns keeps
// nothing (held): it holds the turn's value from before its first read, and
// Forget ended that value.
func TestAPlanForgottenDuringItsReadKeepsNothing(t *testing.T) {
	src := newSource()
	src.addTurn("t1", "remember the word kiwi", "")
	src.addCall(t, "t1", "x-1", t1Last, t1Reply, "end_turn")
	g := &turnsGate{fakeSource: src, entered: make(chan struct{}), release: make(chan struct{})}
	r := New(g)
	done := make(chan error, 1)
	go func() {
		_, err := r.BaseFor("s", "t2")
		done <- err
	}()
	testwait.Recv(t, "the plan reads the session's turns", g.entered)
	r.Forget("s", "t2")
	close(g.release)
	if err := testwait.Recv(t, "the plan", done); err != nil {
		t.Fatal(err)
	}
	if n := r.heldCount(); n != 0 {
		t.Fatalf("%d turns' values stay after Forget", n)
	}
}

// A call that waited for its turn's build, forgotten before it goes on, ends:
// it never takes a build another attempt of the turn made since.
func TestAWaiterGetsItsOwnBuildOrItsEnd(t *testing.T) {
	_, r := twoTurns(t)
	waiting, goOn := make(chan struct{}), make(chan struct{})
	first := r.reading(gocontext.Background())
	first.waited = func() { close(waiting); <-goOn }
	done := make(chan gateway.Rewrite, 1)
	go func() { done <- first.Rewrite("s", "t2", []byte(t2First("which word?")), allBetas) }()
	testwait.Recv(t, "the first build is done", waiting)
	r.Forget("s", "t2")
	// Another attempt of the turn: it builds again, and keeps its own.
	if rw := r.Rewrite("s", "t2", []byte(t2First("which word?")), allBetas); rw.Body == nil {
		t.Fatalf("the next attempt's call: %+v", rw.Events)
	}
	close(goOn)
	if rw := testwait.Recv(t, "the waiter", done); rw.Body != nil || rw.Refuse == nil {
		t.Fatalf("the forgotten attempt's waiter went on with the next attempt's build")
	}
}

// A call the turn's attempt ended under (Forget) keeps nothing, whenever it goes
// on: at the vendor's answer, which gives its notes, or while it still reads
// them. It holds the value it came in with, and looks up no new one.
func TestACallThatOutlivesItsTurnKeepsNothing(t *testing.T) {
	waiting := func() *fakeNotes {
		text := notice.Of(notice.Note, "a note")
		return &fakeNotes{waiting: []event.Added{{Kind: event.AddedNote, Text: text, Bytes: len(text), Note: 7}}}
	}
	t.Run("the vendor's answer", func(t *testing.T) {
		_, r := twoTurns(t)
		r.SetNotes(waiting())
		rw := r.Rewrite("s", "t2", []byte(t2First("which word?")), allBetas)
		if rw.Body == nil || rw.Replied == nil {
			t.Fatalf("the call took no note: %+v", rw)
		}
		r.Forget("s", "t2")
		if evs := rw.Replied(200); len(evs) != 1 {
			t.Errorf("the note the vendor took is not recorded: %+v", evs)
		}
		if n := r.heldCount(); n != 0 {
			t.Errorf("%d turns' values stay after Forget", n)
		}
	})
	t.Run("the notes' read", func(t *testing.T) {
		src, _ := twoTurns(t)
		g := &notesGate{fakeSource: src, entered: make(chan struct{}), release: make(chan struct{})}
		r := New(g)
		r.SetNotes(waiting())
		done := make(chan gateway.Rewrite, 1)
		go func() { done <- r.Rewrite("s", "t2", []byte(t2First("which word?")), allBetas) }()
		testwait.Recv(t, "the call reads its notes", g.entered)
		r.Forget("s", "t2")
		close(g.release)
		if rw := testwait.Recv(t, "the call", done); rw.Refuse == nil || rw.Refuse.Status != http.StatusServiceUnavailable {
			t.Errorf("a call whose turn ended: %+v", rw.Refuse)
		}
		if n := r.heldCount(); n != 0 {
			t.Errorf("%d turns' values stay after Forget", n)
		}
	})
}

func TestACallForgottenDuringItsFirstReadKeepsNothing(t *testing.T) {
	for _, nextAttempt := range []bool{false, true} {
		name := "no next attempt"
		if nextAttempt {
			name = "next attempt already planned"
		}
		t.Run(name, func(t *testing.T) {
			src, live := twoTurns(t)
			gate := &turnStartGate{fakeSource: src, entered: make(chan struct{}), release: make(chan struct{})}
			r := New(gate)
			req := []byte(t2First("which word?"))
			done := make(chan gateway.Rewrite, 1)
			go func() { done <- r.Rewrite("s", "t2", req, allBetas) }()
			testwait.Recv(t, "the call reads its turn start", gate.entered)
			r.Forget("s", "t2")

			var next *held
			var planErr error
			if nextAttempt {
				started := src.order
				src.order = started[1:]
				_, planErr = r.BaseFor("s", "t2")
				src.order = started
				next = r.heldOf("s", "t2")
			}
			close(gate.release)
			testwait.Recv(t, "the forgotten call", done)

			if nextAttempt && (planErr != nil || next == nil || next.base == nil) {
				t.Fatalf("the next attempt did not keep its plan: %v", planErr)
			}
			if got := r.heldOf("s", "t2"); got != next || r.fitOf("s", "t2") != nil {
				t.Errorf("the forgotten call populated or replaced attempt state (%d entries)", r.heldCount())
			}
			if _, cached := r.turns[[2]string{"s", "t2"}]; cached {
				t.Error("the forgotten call cached its turn start")
			}
			want := live.Rewrite("s", "t2", req, allBetas)
			if got := r.Rewrite("s", "t2", req, allBetas); want.Replayed == 0 || got.Refuse != nil || !bytes.Equal(got.Body, want.Body) {
				t.Fatal("the next attempt did not get the expected history")
			}
		})
	}
}

type turnStartGate struct {
	*fakeSource
	entered, release chan struct{}
	once             atomic.Bool
	failLater        bool
}

func (g *turnStartGate) TurnStart(session, turn string) (string, int, string, bool, bool, error) {
	if turn == "t2" {
		if g.once.CompareAndSwap(false, true) {
			close(g.entered)
			<-g.release
		} else if g.failLater {
			return "", 0, "", false, false, errors.New("turn start unreadable")
		}
	}
	return g.fakeSource.TurnStart(session, turn)
}

func TestUnresolvedCurrentTurnKeepsNoAttempt(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		missing, start, budget bool
	}{
		{name: "missing turn", missing: true},
		{name: "start read failed", start: true},
		{name: "budget read failed", budget: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, _ := twoTurns(t)
			if tc.missing {
				delete(src.turns, "t2")
			}
			fault := &turnReadFault{fakeSource: src, start: tc.start, budget: tc.budget}
			r := New(fault)
			r.fillHeld(src, memoMax)
			rw := r.Rewrite("s", "t2", []byte(t2First("which word?")), allBetas)
			if tc.missing {
				if rw.Body != nil || rw.Refuse != nil {
					t.Fatal("a missing turn did not pass through unchanged")
				}
			} else if rw.Refuse == nil || rw.Refuse.Status != http.StatusServiceUnavailable {
				t.Fatal("a failed read did not get a retryable refusal")
			}
			if got := r.heldCount(); got != memoMax || r.heldOf("s", "t2") != nil {
				t.Errorf("the unresolved call changed the retained memo: %d entries, want %d existing entries", got, memoMax)
			}
			if len(r.starting) != 0 {
				t.Error("the unresolved call left its initial read registered")
			}
		})
	}
}

func TestFailedCurrentTurnReadKeepsLiveAttempt(t *testing.T) {
	src, live := twoTurns(t)
	gate := &turnStartGate{fakeSource: src, entered: make(chan struct{}), release: make(chan struct{}), failLater: true}
	r := New(gate)
	req := []byte(t2First("which word?"))
	done := make(chan gateway.Rewrite, 1)
	go func() { done <- r.Rewrite("s", "t2", req, allBetas) }()
	testwait.Recv(t, "the live call reads its turn start", gate.entered)

	failed := r.Rewrite("s", "t2", req, allBetas)
	key := [2]string{"s", "t2"}
	r.mu.Lock()
	starting := r.starting[key]
	r.mu.Unlock()
	src.order = src.order[1:]
	_, planErr := r.BaseFor("s", "t2")
	planned := r.heldOf("s", "t2")
	again := r.Rewrite("s", "t2", req, allBetas)
	after := r.heldOf("s", "t2")
	close(gate.release)
	got := testwait.Recv(t, "the live call", done)

	if failed.Refuse == nil || again.Refuse == nil {
		t.Fatal("both failed reads should be refused")
	}
	if planErr != nil || starting == nil || planned != starting || after != planned || planned.base == nil {
		t.Fatalf("a failed read lost the live attempt or its plan: %v", planErr)
	}
	want := live.Rewrite("s", "t2", req, allBetas)
	if want.Replayed == 0 || got.Refuse != nil || !bytes.Equal(got.Body, want.Body) {
		t.Fatal("the live call did not get the expected history")
	}
}

type turnReadFault struct {
	*fakeSource
	start, budget bool
}

func (f *turnReadFault) TurnStart(session, turn string) (string, int, string, bool, bool, error) {
	if turn == "t2" && f.start {
		return "", 0, "", false, false, errors.New("turn start unreadable")
	}
	return f.fakeSource.TurnStart(session, turn)
}

func (f *turnReadFault) TurnBudget(session, turn string) (float64, bool, error) {
	if turn == "t2" && f.budget {
		return 0, false, errors.New("turn budget unreadable")
	}
	return f.fakeSource.TurnBudget(session, turn)
}

// notesGate is a source whose first TurnNotes waits for release.
type notesGate struct {
	*fakeSource
	entered, release chan struct{}
	once             atomic.Bool
}

func (g *notesGate) TurnNotes(session, turn string) ([]store.GivenNote, error) {
	if g.once.CompareAndSwap(false, true) {
		close(g.entered)
		<-g.release
	}
	return g.fakeSource.TurnNotes(session, turn)
}

// startsOnce is a source whose first TurnStarts fails, as a read of control
// that fails for a moment.
type startsOnce struct {
	*fakeSource
	failed atomic.Bool
}

func (s *startsOnce) TurnStarts(session string) ([]Start, error) {
	if s.failed.CompareAndSwap(false, true) {
		return nil, errors.New("control did not answer")
	}
	return startsOf(s.fakeSource, session)
}

func (s *startsOnce) TurnPrompts(session string, turns []string) (map[string]string, error) {
	return promptsOf(s.fakeSource, turns), nil
}

// A read of the record that fails once is answered 503, in each format's
// error shape, which each agent's harness sends again (Replayer.unread); the
// same request again gets the history a read that never failed gives, within
// its budget. A request whose history cannot be placed stays a 400.
func TestAReadThatFailsOnceIsAnsweredUnread(t *testing.T) {
	for _, s := range []session{claudeSession, codexSession, chatSession} {
		t.Run(s.name, func(t *testing.T) {
			_, src := s.runSrc(t, 10, 12000)
			src.addTurn("t11", turnPrompt(11), "t10")
			share := float64(12000) / float64(settings.ModelWindow(s.model))
			req := []byte(s.first(11, turnPrompt(11)))
			r := s.newR(&startsOnce{fakeSource: src})
			r.SetBudget(func() float64 { return share })
			rw := r.Rewrite("s", "t11", req, allBetas)
			if rw.Refuse == nil || rw.Refuse.Status != http.StatusServiceUnavailable || rw.Body != nil {
				t.Fatalf("the failed read was answered %+v", rw.Refuse)
			}
			if !strings.Contains(string(rw.Refuse.Body), "agentbus replay: the store could not be read") ||
				strings.Contains(string(rw.Refuse.Body), "invalid_request_error") {
				t.Fatalf("the failed read says %s", rw.Refuse.Body)
			}
			if len(rw.Events) != 1 || rw.Events[0].Kind != event.ReplayFailed {
				t.Fatalf("events %+v", rw.Events)
			}
			again := r.Rewrite("s", "t11", req, allBetas)
			want := s.newR(src)
			want.SetBudget(func() float64 { return share })
			w := want.Rewrite("s", "t11", req, allBetas)
			if w.Body == nil || !slices.ContainsFunc(w.Events, func(e event.Event) bool { return e.Kind == event.HistoryShortened }) {
				t.Fatal("the history is not over the budget: the test proves nothing")
			}
			if again.Refuse != nil || !bytes.Equal(again.Body, w.Body) {
				t.Fatalf("the request sent again got another answer (%d bytes, want %d)", len(again.Body), len(w.Body))
			}
		})
	}
}
