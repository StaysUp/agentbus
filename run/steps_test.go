package run

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/store"
)

// The waits of a turn's start are steps on its run.started (#1033), timed by
// the engine's clock, which a test hands it: no test waits for one.

// testClock is a clock a test moves by hand.
type testClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *testClock) move(d time.Duration) {
	c.mu.Lock()
	c.at = c.at.Add(d)
	c.mu.Unlock()
}

// slowHistory is the engine's reader of a session's history, whose read of
// the earlier turns as text moves the test's clock on, as a read of
// control's record that takes that long would.
type slowHistory struct {
	*store.Store
	clock *testClock
	took  time.Duration
}

func (h slowHistory) Transcript(session string) ([]store.TranscriptTurn, error) {
	h.clock.move(h.took)
	return h.Store.Transcript(session)
}

// stepsEngine is an engine whose turns start no agent: its program is not
// there, so a start ends at the child's start, after run.started is stored.
// took is how long its history read takes by clk.
func stepsEngine(t *testing.T, clk *testClock, took time.Duration) (*Engine, *store.Store, *[]string) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	var mu sync.Mutex
	logs := &[]string{}
	e, err := New(Config{TurnTempRoot: testTurnTempRoot(t), TurnTempOwner: "test", Store: st, BaseURL: "http://127.0.0.1:1", ToolsFiles: t.TempDir(),
		History: slowHistory{Store: st, clock: clk, took: took}, Now: clk.now,
		Wire: func(string, string, Access) (Launch, error) {
			return Launch{Path: filepath.Join(t.TempDir(), "no-agent-here")}, nil
		},
		Logf: func(f string, a ...any) {
			mu.Lock()
			*logs = append(*logs, fmt.Sprintf(f, a...))
			mu.Unlock()
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.StopAll)
	return e, st, logs
}

// runStarted is the run.started of turn in st.
func runStarted(t *testing.T, st *store.Store, session, turn string) event.Event {
	t.Helper()
	evs, err := st.WholeEvents(event.RunStarted, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.Session == session && e.Turn == turn {
			return e
		}
	}
	t.Fatalf("no run.started of %s: %+v", turn, evs)
	return event.Event{}
}

// A history read that takes 29 s by the engine's clock is the start's
// history step, with the reads the runner counted, and a line of the
// service log.
func TestASlowHistoryReadIsTheStartsHistoryStep(t *testing.T) {
	clk := &testClock{at: time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)}
	e, st, logs := stepsEngine(t, clk, 29*time.Second)
	steps := NewSteps(clk.now, func() (int64, int64) { return 118, 70_000_000 })
	// The runner's own wait before it asked the engine: 2 s.
	endWait := steps.Begin(event.StepWait)
	clk.move(2 * time.Second)
	endWait()
	_, err := e.Start(Request{Steps: steps, Harness: "claude", Folder: t.TempDir(), NewSession: "s1", Turn: "t_slow", Prompt: "hello"})
	if err == nil {
		t.Fatal("a turn whose program is not there started")
	}
	got := runStarted(t, st, "s1", "t_slow").Steps
	want := []event.TurnStep{{Step: event.StepWait, MS: 2000}, {Step: event.StepHistory, MS: 29000, Reads: 118, Bytes: 70_000_000}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("run.started steps %+v, want %+v", got, want)
	}
	all := strings.Join(*logs, "\n")
	for _, line := range []string{"turn.step turn=t_slow step=wait ms=2000", "turn.step turn=t_slow step=history ms=29000 reads=118 bytes=70000000"} {
		if !strings.Contains(all, line) {
			t.Errorf("the service log lacks %q:\n%s", line, all)
		}
	}
}

// A start with nothing to read and nothing that took a millisecond records
// no steps at all: absent, never a step of 0 made up.
func TestAStartWithNothingToReadHasNoSteps(t *testing.T) {
	clk := &testClock{at: time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)}
	e, st, logs := stepsEngine(t, clk, 0)
	steps := NewSteps(clk.now, func() (int64, int64) { return 0, 0 })
	if _, err := e.Start(Request{Steps: steps, Harness: "claude", Folder: t.TempDir(), NewSession: "s1", Turn: "t_none", Prompt: "hello"}); err == nil {
		t.Fatal("a turn whose program is not there started")
	}
	if got := runStarted(t, st, "s1", "t_none"); got.Steps != nil {
		t.Fatalf("run.started steps %+v, want none", got.Steps)
	}
	if all := strings.Join(*logs, "\n"); strings.Contains(all, "turn.step") {
		t.Fatalf("the service log has a step of a start that took none:\n%s", all)
	}
}

// A wall clock that goes back during a step gives a step of 0, never below:
// with a read it is kept, as a step of no time.
func TestAStepIsNeverBelowZero(t *testing.T) {
	clk := &testClock{at: time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)}
	e, st, _ := stepsEngine(t, clk, -time.Hour)
	steps := NewSteps(clk.now, func() (int64, int64) { return 1, 10 })
	if _, err := e.Start(Request{Steps: steps, Harness: "claude", Folder: t.TempDir(), NewSession: "s1", Turn: "t_back", Prompt: "hello"}); err == nil {
		t.Fatal("a turn whose program is not there started")
	}
	got := runStarted(t, st, "s1", "t_back").Steps
	if len(got) != 1 || got[0] != (event.TurnStep{Step: event.StepHistory, MS: 0, Reads: 1, Bytes: 10}) {
		t.Fatalf("run.started steps %+v, want one history step of 0 ms with its read", got)
	}
}
