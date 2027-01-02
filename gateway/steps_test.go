package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/testwait"
)

// What the runner's gateway did with a turn's first call before sending it
// on is a step of that call's model.requested (#1033), and its time is the
// request line's prepare_ms: by the gateway's clock, which a test moves.

// slowRewriter prepares a call in took by the gateway's clock, making reads
// reads of control's record of 1,000 bytes each for it (Meter).
type slowRewriter struct {
	mu    sync.Mutex
	at    time.Time
	took  time.Duration
	reads int
}

func (s *slowRewriter) now() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.at
}

func (s *slowRewriter) Rewrite(string, string, []byte, Betas) Rewrite { return Rewrite{} }

func (s *slowRewriter) RewriteContext(ctx context.Context, _, _ string, _ []byte, _ Betas) Rewrite {
	s.mu.Lock()
	s.at = s.at.Add(s.took)
	s.mu.Unlock()
	if m := MeterOf(ctx); m != nil {
		for range s.reads {
			m.Read(1000)
		}
	}
	return Rewrite{}
}

// stepsOf is the steps of the model.requested among evs.
func stepsOf(t *testing.T, evs []event.Event) []event.TurnStep {
	t.Helper()
	for _, e := range evs {
		if e.Kind == event.ModelRequested {
			return e.Steps
		}
	}
	t.Fatalf("no model.requested: %+v", evs)
	return nil
}

func TestAFirstCallsPreparingIsItsHistoryStep(t *testing.T) {
	sr := &slowRewriter{at: time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC), took: 26 * time.Second, reads: 3}
	g, mem, _, _ := leftGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, okReply)
	}), sr)
	g.now = sr.now
	g.SetPrompts(promptsOf(map[string]string{"t_1": "hi"}))
	post := func(body string) ([]event.Event, *Prepared) {
		t.Helper()
		before := len(mem.Events())
		req, prep := NotePrepared(httptest.NewRequest("POST", "/s/s1/t/t_1/v1/messages", strings.NewReader(body)))
		rec := httptest.NewRecorder()
		g.ServeHTTP(rec, req)
		settled(t, g, "s1", "t_1")
		return mem.Events()[before:], prep
	}
	// The turn's first call on its line: 26 s and three reads.
	evs, prep := post(runBody)
	want := []event.TurnStep{{Step: event.StepHistory, MS: 26000, Reads: 3, Bytes: 3000}}
	if got := stepsOf(t, evs); len(got) != 1 || got[0] != want[0] {
		t.Fatalf("the first call's steps %+v, want %+v", got, want)
	}
	if !prep.Set || prep.MS != 26000 {
		t.Fatalf("the first call's prepare_ms %+v, want 26000", *prep)
	}
	// A later call of the line is prepared as long, and carries no steps:
	// only its time, in the request line.
	evs, prep = post(runBody)
	if got := stepsOf(t, evs); got != nil {
		t.Fatalf("a later call's steps %+v, want none", got)
	}
	if !prep.Set || prep.MS != 26000 {
		t.Fatalf("a later call's prepare_ms %+v, want 26000", *prep)
	}
	// A side call that offers no tools goes past the rewriter: no steps,
	// and it is sent on at once.
	evs, prep = post(`{"model":"m","messages":[{"role":"user","content":"a title"}]}`)
	if got := stepsOf(t, evs); got != nil {
		t.Fatalf("a side call's steps %+v, want none", got)
	}
	if !prep.Set || prep.MS != 0 {
		t.Fatalf("a side call's prepare_ms %+v, want 0", *prep)
	}
}

// A first call prepared in no time with nothing read carries no steps: a
// step of 0 is never made up.
func TestAFirstCallPreparedAtOnceHasNoSteps(t *testing.T) {
	sr := &slowRewriter{at: time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)}
	g, mem, _, _ := leftGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, okReply)
	}), sr)
	g.now = sr.now
	g.SetPrompts(promptsOf(map[string]string{"t_1": "hi"}))
	g.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/s/s1/t/t_1/v1/messages", strings.NewReader(runBody)))
	settled(t, g, "s1", "t_1")
	if got := stepsOf(t, mem.Events()); got != nil {
		t.Fatalf("steps %+v, want none", got)
	}
}

// A turn's first call that control's relay carries: what the runner's gateway
// measured is on the one model.requested of the call in control's record, and
// the vendor never gets the header it came in.
func TestARelayedFirstCallsStepsAreOnControlsRecord(t *testing.T) {
	vendors := make(chan http.Header, 2)
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		vendors <- r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, okReply)
	}))
	defer vendor.Close()
	relay, control, recorded, _ := relayFor(t, vendor.URL, nil)
	u, err := url.Parse(relay.URL + "/relay/anthropic")
	if err != nil {
		t.Fatal(err)
	}
	// 27 minutes and 70 MB: past the bound of EditedHeader's other counts.
	sr := &slowRewriter{at: time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC), took: 27 * time.Minute, reads: 70_000}
	runner := New(u, anthropic.Adapter{}, &event.Memory{})
	defer runner.Close()
	runner.now = sr.now
	runner.SendExchange()
	runner.SetRewriter(sr)
	runner.SetPrompts(promptsOf(map[string]string{"t_1": "hi"}))
	for range 2 {
		runner.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/s/s1/t/t_1/v1/messages", strings.NewReader(runBody)))
		settled(t, runner, "s1", "t_1")
		if h := testwait.Recv(t, "the vendor's call", vendors); h.Get(EditedHeader) != "" {
			t.Fatalf("the vendor got %s: %q", EditedHeader, h.Get(EditedHeader))
		}
	}
	settled(t, control, "s1", "t_1")
	var got [][]event.TurnStep
	for _, e := range recorded.Events() {
		if e.Kind == event.ModelRequested {
			got = append(got, e.Steps)
		}
	}
	want := event.TurnStep{Step: event.StepHistory, MS: 27 * 60 * 1000, Reads: 70_000, Bytes: 70_000_000}
	if len(got) != 2 || len(got[0]) != 1 || got[0][0] != want || got[1] != nil {
		t.Fatalf("control's record has the steps %+v; want %+v on the first call and none on the second", got, want)
	}
}

// StepsOf reads three counts of fixed words, and no text.
func TestStepsOfReadsOnlyItsCounts(t *testing.T) {
	for v, want := range map[string][]event.TurnStep{
		"history,notes,thinking_dropped=4,history_ms=12,history_reads=3,history_bytes=900": {{Step: event.StepHistory, MS: 12, Reads: 3, Bytes: 900}},
		"history_reads=1": {{Step: event.StepHistory, Reads: 1}},
		"":                nil,
		"history":         nil,
		"history_ms=-5":   nil,
		"history_ms=0":    nil,
		"history_ms=sk-ant-secret,home_ms=7,history_ms": nil,
		"history_ms=99999999999999999999":               nil,
	} {
		if got := StepsOf(v); !slices.Equal(got, want) {
			t.Errorf("StepsOf(%q) = %+v, want %+v", v, got, want)
		}
	}
}
