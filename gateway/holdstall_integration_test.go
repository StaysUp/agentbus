//go:build integration

package gateway

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/testwait"
)

// askGuard asks for git push on every turn, and lets anything else run.
type askGuard struct{}

func (askGuard) Forbid(string, string) []string    { return nil }
func (askGuard) Ask(string, string) []string       { return []string{"git push"} }
func (askGuard) Allow(string, string) []string     { return nil }
func (askGuard) AllowOnce(string, string) []string { return nil }
func (askGuard) CopyWrite(string, string) []string { return nil }
func (askGuard) Unlisted(string, string) Decision  { return Allow }

// stalledAgent is the agent's end of its connection once it stops reading
// mid-hold: the reply up to the hold passes, and from the first ping on a
// write waits as one into a full socket does: until the write deadline set
// on it passes on the gateway's clock, or for good when none is set. It
// records each deadline set.
type stalledAgent struct {
	http.ResponseWriter
	now       func() time.Time // the gateway's clock
	mu        sync.Mutex
	deadlines []time.Time
	stalled   bool
	failedAt  time.Time     // when a stalled write failed at its deadline
	gone      chan struct{} // closed by the test's cleanup
}

func (a *stalledAgent) SetWriteDeadline(t time.Time) error {
	a.mu.Lock()
	a.deadlines = append(a.deadlines, t)
	a.mu.Unlock()
	return nil
}

func (a *stalledAgent) deadline() time.Time {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.deadlines) == 0 {
		return time.Time{}
	}
	return a.deadlines[len(a.deadlines)-1]
}

func (a *stalledAgent) Write(p []byte) (int, error) {
	a.mu.Lock()
	a.stalled = a.stalled || bytes.Contains(p, []byte(`"type": "ping"`))
	stalled := a.stalled
	a.mu.Unlock()
	if !stalled {
		return a.ResponseWriter.Write(p)
	}
	d := a.deadline()
	if d.IsZero() {
		<-a.gone // no deadline: the write waits as long as the agent stalls
		return 0, io.ErrClosedPipe
	}
	// The kernel fails the write once its deadline passes. Each read of the
	// gateway's clock moves it on, so it passes after a few reads.
	now := a.now()
	for now.Before(d) {
		now = a.now()
	}
	a.mu.Lock()
	a.failedAt = now
	a.mu.Unlock()
	return 0, os.ErrDeadlineExceeded
}

func (a *stalledAgent) Flush() { a.ResponseWriter.(http.Flusher).Flush() }

// readingAgent reads everything, and calls seen on the first ping it reads.
// It records each write deadline set on it.
type readingAgent struct {
	http.ResponseWriter
	seen      func()
	once      sync.Once
	mu        sync.Mutex
	deadlines []time.Time
}

func (a *readingAgent) SetWriteDeadline(t time.Time) error {
	a.mu.Lock()
	a.deadlines = append(a.deadlines, t)
	a.mu.Unlock()
	return nil
}

func (a *readingAgent) Write(p []byte) (int, error) {
	n, err := a.ResponseWriter.Write(p)
	if bytes.Contains(p, []byte(`"type": "ping"`)) {
		a.once.Do(a.seen)
	}
	return n, err
}

func (a *readingAgent) Flush() { a.ResponseWriter.(http.Flusher).Flush() }

// holdServer is a gateway that asks for git push, in front of a vendor that
// streams a reply calling it, served to the agent through wrap. Its clock
// moves 5 ms each time it is read (tickingClock), so the hold polls, pings
// and times out in one order however slow the machine is.
func holdServer(t *testing.T, d Decider, timeout time.Duration, wrap func(*Gateway, http.ResponseWriter) http.ResponseWriter) (*httptest.Server, *event.Memory) {
	t.Helper()
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, anthropicAskStream)
	}))
	t.Cleanup(vendor.Close)
	u, _ := url.Parse(vendor.URL)
	mem := &event.Memory{}
	g := New(u, anthropic.Adapter{}, mem)
	g.now = tickingClock(5 * time.Millisecond)
	g.SetGuard(askGuard{})
	g.SetDecider(d)
	g.SetHoldTiming(timeout, 30*time.Millisecond, 10*time.Millisecond)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { g.ServeHTTP(wrap(g, w), r) }))
	t.Cleanup(func() { srv.Close(); g.Close() })
	return srv, mem
}

// An agent that stops reading while its call is held cannot keep the hold
// past its time: the ping it does not read fails at the hold's deadline, and
// the hold ends as its timeout does, the call refused and the approval
// decided with "no one answered in time". Before, the ping's write blocked
// the hold's next step, so the approval stayed pending for as long as the
// agent kept the connection open (#129).
func TestHoldEndsOnTimeWhenTheAgentStopsReading(t *testing.T) {
	gone := make(chan struct{})
	var agent *stalledAgent
	srv, mem := holdServer(t, &fakeDecider{}, 120*time.Millisecond, func(g *Gateway, w http.ResponseWriter) http.ResponseWriter {
		agent = &stalledAgent{ResponseWriter: w, now: g.now, gone: gone}
		return agent
	})
	// After holdServer's, so it runs first: a stalled write lets go, and the
	// server can close.
	t.Cleanup(func() { close(gone) })
	go func() {
		resp, err := http.Post(srv.URL+"/s/s1/t/t_1/v1/messages", "application/json", strings.NewReader(runBody))
		if err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}()
	testwait.Until(t, "the stalled hold to be decided", func() bool { _, dec, _ := decisions(mem); return dec == 1 })
	if _, _, text := decisions(mem); text != "no one answered in time" {
		t.Fatalf("the hold ended with %q", text)
	}
	agent.mu.Lock()
	failedAt, set := agent.failedAt, append([]time.Time(nil), agent.deadlines...)
	agent.mu.Unlock()
	if len(set) == 0 || set[0].IsZero() || failedAt.IsZero() {
		t.Fatalf("the hold set no write deadline the stalled ping failed at (deadlines %v)", set)
	}
	refused := 0
	for _, e := range mem.Events() {
		if e.Kind == event.ToolRefused && e.ToolID == "toolu_1" {
			refused++
		}
	}
	if refused != 1 {
		t.Fatalf("%d tool.refused for the held call, want 1", refused)
	}
}

// An agent that keeps reading gets the hold's pings and then the reply: a
// person's allow, given once the agent has read a ping, passes the call
// unchanged, and the hold's write deadline is cleared before the reply is
// written, so it is written as any other.
func TestHoldAllowReachesAReadingAgent(t *testing.T) {
	d := &fakeDecider{}
	var agent *readingAgent
	srv, mem := holdServer(t, d, 10*time.Second, func(_ *Gateway, w http.ResponseWriter) http.ResponseWriter {
		agent = &readingAgent{ResponseWriter: w, seen: func() { d.set(true) }}
		return agent
	})
	resp, err := http.Post(srv.URL+"/s/s1/t/t_1/v1/messages", "application/json", strings.NewReader(runBody))
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	if !strings.Contains(out, `"type": "ping"`) || strings.Contains(out, RefusedPrefix) || !strings.Contains(out, "toolu_1") {
		t.Fatalf("the agent's reply:\n%s", out)
	}
	if _, dec, _ := decisions(mem); dec != 0 {
		t.Fatalf("the gateway recorded %d decisions for a person's allow", dec)
	}
	agent.mu.Lock()
	set := append([]time.Time(nil), agent.deadlines...)
	agent.mu.Unlock()
	if len(set) < 2 || set[0].IsZero() || !set[len(set)-1].IsZero() {
		t.Fatalf("want the hold's write deadline set, then cleared before the reply; got %v", set)
	}
}
