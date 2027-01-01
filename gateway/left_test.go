package gateway

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/testwait"
)

// leftRewriter prepares a call until the agent leaves it (ContextRewriter).
type leftRewriter struct {
	started chan struct{}
	stopped atomic.Bool // RewriteContext saw the call's context end
	plain   atomic.Bool // the gateway asked Rewrite, which cannot see the agent leave
}

func (l *leftRewriter) Rewrite(string, string, []byte, Betas) Rewrite {
	l.plain.Store(true)
	close(l.started)
	return Rewrite{}
}

func (l *leftRewriter) RewriteContext(ctx context.Context, _, _ string, _ []byte, _ Betas) Rewrite {
	close(l.started)
	<-ctx.Done()
	l.stopped.Store(true)
	return Rewrite{Left: true}
}

// logLines keeps the gateway's service log lines.
type logLines struct {
	mu    sync.Mutex
	lines []string
}

func (l *logLines) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
}

func (l *logLines) all() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

// leftGateway is a gateway whose vendor is upstream, logging to a logLines.
func leftGateway(t *testing.T, upstream http.Handler, rw Rewriter) (*Gateway, *event.Memory, *logLines, *atomic.Int32) {
	t.Helper()
	var sent atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		upstream.ServeHTTP(w, r)
	}))
	t.Cleanup(up.Close)
	u, _ := url.Parse(up.URL)
	mem := &event.Memory{}
	g := New(u, anthropic.Adapter{}, mem)
	if rw != nil {
		g.SetRewriter(rw)
	}
	logs := &logLines{}
	g.SetLog(logs.logf)
	t.Cleanup(g.Close)
	return g, mem, logs, &sent
}

// A call the agent leaves while it is prepared (#1036): the preparing sees
// the call's context end and stops, the call goes to no vendor, its record
// says the agent closed it, the turn settles, and the log says the agent
// left, not 502.
func TestACallLeftWhilePreparedStops(t *testing.T) {
	lr := &leftRewriter{started: make(chan struct{})}
	g, mem, logs, sent := leftGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, okReply)
	}), lr)
	ctx, leave := context.WithCancel(context.Background())
	req := httptest.NewRequestWithContext(ctx, "POST", "/s/s1/t/t_1/v1/messages", strings.NewReader(runBody))
	rec := httptest.NewRecorder()
	served := make(chan struct{})
	go func() { g.ServeHTTP(rec, req); close(served) }()
	testwait.Recv(t, "the call is prepared", lr.started)
	leave()
	testwait.Recv(t, "the call is answered", served)
	if lr.plain.Load() || !lr.stopped.Load() {
		t.Fatalf("the preparing did not see the agent leave (asked without its context: %v)", lr.plain.Load())
	}
	if n := sent.Load(); n != 0 {
		t.Fatalf("a call the agent left reached the vendor %d times", n)
	}
	if rec.Code != StatusAgentLeft {
		t.Fatalf("answered %d, want %d", rec.Code, StatusAgentLeft)
	}
	settled(t, g, "s1", "t_1")
	var requested, closed bool
	for _, e := range mem.Events() {
		requested = requested || e.Kind == event.ModelRequested
		closed = closed || (e.Kind == event.ModelResponded && e.Status == 0 && e.Error == AgentClosed)
	}
	if !requested || !closed {
		t.Fatalf("the record does not hold the call as one the agent closed: %+v", mem.Events())
	}
	if l := logs.all(); !strings.Contains(l, "gateway.agent_left") || !strings.Contains(l, "sent=false") {
		t.Fatalf("the log does not say the agent left:\n%s", l)
	}
}

// A call the agent leaves while the vendor answers is answered and logged
// as one it left, never as a 502 (#1036).
func TestACallLeftWhileSentIsNoFailure(t *testing.T) {
	arrived, release := make(chan struct{}), make(chan struct{})
	g, _, logs, _ := leftGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(arrived)
		<-release
	}), nil)
	t.Cleanup(func() { close(release) }) // before the vendor closes
	ctx, leave := context.WithCancel(context.Background())
	req := httptest.NewRequestWithContext(ctx, "POST", "/s/s1/t/t_1/v1/messages", strings.NewReader(runBody))
	rec := httptest.NewRecorder()
	served := make(chan struct{})
	go func() { g.ServeHTTP(rec, req); close(served) }()
	testwait.Recv(t, "the call reached the vendor", arrived)
	leave()
	testwait.Recv(t, "the call is answered", served)
	if rec.Code != StatusAgentLeft {
		t.Fatalf("answered %d, want %d", rec.Code, StatusAgentLeft)
	}
	if l := logs.all(); !strings.Contains(l, "gateway.agent_left") || !strings.Contains(l, "sent=true") {
		t.Fatalf("the log does not say the agent left:\n%s", l)
	}
}
