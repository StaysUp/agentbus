//go:build integration

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/packages/packagestest"
	"github.com/staysup/agentbus/testwait"
)

// Every wait AgentBus adds to a turn is a step with its time, in the record
// (#1033), across processes: control (agentbus server) and a runner
// (agentbus runner). A proxy in front of control holds one of the runner's
// reads of a session's history, and while it holds it the test moves the
// runner's clock on 29 s (AGENTBUS_TEST_CLOCK_SKEW_FILE): that read then
// takes 29 s by the runner's clock, and no one waits for it.

// readGate is a proxy in front of control that holds the first read of a
// session's history (POST .../attempts/{id}/read) once armed, until let go.
type readGate struct {
	mu    sync.Mutex
	armed bool
	held  chan struct{} // closed once a read is held
	go_   chan struct{} // closed to let it go
	srv   *httptest.Server
}

func newReadGate(t *testing.T, control string) *readGate {
	g := &readGate{held: make(chan struct{}), go_: make(chan struct{})}
	u := mustURL(control)
	p := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) { r.SetURL(u) }, FlushInterval: -1}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/read") {
			g.mu.Lock()
			hold := g.armed
			g.armed = false
			g.mu.Unlock()
			if hold {
				close(g.held)
				<-g.go_
			}
		}
		p.ServeHTTP(w, r)
	}))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *readGate) arm() {
	g.mu.Lock()
	g.armed = true
	g.mu.Unlock()
}

// turnSteps is what GET /api/v0/turns/{id} answers of a turn's times and steps.
type turnSteps struct {
	Asked      string           `json:"asked"`
	Taken      string           `json:"taken"`
	Started    string           `json:"started"`
	StartSteps []event.TurnStep `json:"start_steps"`
	CallSteps  []event.TurnStep `json:"call_steps"`
}

func (x *xproc) turnSteps(turn string) (turnSteps, string) {
	x.t.Helper()
	code, b := x.get("/api/v0/turns/" + turn)
	var v struct {
		Turn turnSteps `json:"turn"`
	}
	if code != 200 || json.Unmarshal(b, &v) != nil {
		x.t.Fatalf("turn %s: %d %s", turn, code, b)
	}
	return v.Turn, string(b)
}

// stepNamed is the step of steps named name, and whether there is one.
func stepNamed(steps []event.TurnStep, name string) (event.TurnStep, bool) {
	for _, s := range steps {
		if s.Step == name {
			return s, true
		}
	}
	return event.TurnStep{}, false
}

func TestXProcATurnsStepsAreInTheRecord(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	skew := filepath.Join(t.TempDir(), "skew")
	v := newXVendor(t)
	x := startServerUpstream(t, v.srv.URL, "claude")
	bodies, _ := json.Marshal(map[string][]string{"*": {xFresh()}})
	x.setAgentEnv("ABTEST_FAKE_BODIES="+string(bodies), "AGENTBUS_TEST_CLOCK_SKEW_FILE="+skew)
	g := newReadGate(t, x.base)
	x.addRunnerVia(g.srv.URL, "far", folder)
	fs := x.folders()
	session := x.runTurns(fs[0].Ref, fs[0].Machine, "remember the word kiwi")

	// The session's second turn: its runner's first read of the history
	// is held, and the runner's clock moves on 29 s while it is.
	g.arm()
	code, st := x.startTurnX(map[string]any{"agent": "claude", "prompt": "which word?", "session": session})
	if code/100 != 2 || st.Turn == "" {
		t.Fatalf("turn 2: %d %+v", code, st)
	}
	testwait.Recv(t, "a read of turn 2's history held", g.held)
	if err := os.WriteFile(skew, []byte("29000"), 0o600); err != nil {
		t.Fatal(err)
	}
	close(g.go_)
	waitFor(t, "turn 2 ended", func() bool {
		_, b := x.get("/api/v0/turns/" + st.Turn)
		return strings.Contains(string(b), `"state":"completed"`) || strings.Contains(string(b), `"state":"failed"`)
	})
	got, raw := x.turnSteps(st.Turn)
	t.Logf("turn 2: %s", raw)
	if !strings.Contains(raw, `"state":"completed"`) {
		t.Fatalf("turn 2 did not complete: %s", raw)
	}
	// Its start: the history step took the 29 s its read was held by the
	// runner's clock, and names the reads of control's record it made.
	h, ok := stepNamed(got.StartSteps, event.StepHistory)
	if !ok || h.MS < 29000 || h.MS > 29000+60000 || h.Reads < 1 || h.Bytes < 1 {
		t.Fatalf("turn 2's start steps %+v: want a history step of 29 s or a little more, with its reads", got.StartSteps)
	}
	// asked, taken and started are all there, in that order: control's
	// queue until taken, the runner's setup after.
	if got.Asked == "" || got.Taken == "" || got.Started == "" || got.Asked > got.Taken {
		t.Fatalf("turn 2's times: asked %q, taken %q, started %q", got.Asked, got.Taken, got.Started)
	}
	// The record holds the same steps on the turn's run.started.
	_, b := x.get("/api/v0/sessions/" + session + "/events")
	var evs struct {
		Events []event.Event `json:"events"`
	}
	if json.Unmarshal(b, &evs) != nil {
		t.Fatalf("events: %s", b)
	}
	var started, requested *event.Event
	for i, e := range evs.Events {
		switch {
		case e.Turn == st.Turn && e.Kind == event.RunStarted:
			started = &evs.Events[i]
		case e.Turn == st.Turn && e.Kind == event.ModelRequested && len(e.Steps) > 0 && requested == nil:
			requested = &evs.Events[i]
		}
	}
	if started == nil || len(started.Steps) != len(got.StartSteps) {
		t.Fatalf("turn 2's run.started %+v, want the steps the turn shows, %+v", started, got.StartSteps)
	}
	if requested != nil && len(got.CallSteps) == 0 || requested == nil && len(got.CallSteps) > 0 {
		t.Fatalf("turn 2's first call's steps: record %+v, turn %+v", requested, got.CallSteps)
	}
	// Each step of the start is a line of the runner's service log, times
	// only; each model call it sent on has its prepare_ms.
	log, _ := os.ReadFile(filepath.Join(stateOf(x.runnerHomes["far"]), "logs", "service.log"))
	m := regexp.MustCompile(`turn\.step turn=` + st.Turn + ` step=history ms=(\d+) reads=\d+ bytes=\d+\n`).FindSubmatch(log)
	if m == nil {
		t.Fatalf("the runner's service log has no history step of turn 2:\n%s", log)
	}
	if ms, _ := strconv.Atoi(string(m[1])); int64(ms) != h.MS {
		t.Fatalf("the service log says the history step took %d ms, the record %d", ms, h.MS)
	}
	if !regexp.MustCompile(`request method=POST path=/v1/messages status=200 duration=\S+ prepare_ms=\d+`).Match(log) {
		t.Fatalf("the runner's request log has no prepare_ms for turn 2's model call:\n%s", log)
	}
}

// A first call that builds the turn's history from control's record, as
// every first call did before 0.8.3 (AGENTBUS_TEST_UNKEPT_HISTORY): its
// model.requested says so, as a history step with the reads it made, apart
// from those of the start. A proxy counts every read the runner makes: the
// two steps' reads are all of them. Both ways a call goes: on the tool's own
// login the runner records it, and on a key control's relay does, once, with the steps the runner's gateway measured
// (gateway.EditedHeader), which no vendor gets.
func TestXProcAFirstCallsStepsAreInTheRecord(t *testing.T) {
	t.Parallel()
	for _, access := range []string{"subscription", "openrouter"} {
		t.Run(access, func(t *testing.T) {
			t.Parallel()
			firstCallsSteps(t, access)
		})
	}
}

func firstCallsSteps(t *testing.T, access string) {
	v := newXVendor(t)
	x := startServerEnv(t, []string{"AGENTBUS_TEST_UPSTREAM=" + v.srv.URL, "AGENTBUS_TEST_OPENROUTER_UPSTREAM=" + v.srv.URL}, "claude")
	bodies, _ := json.Marshal(map[string][]string{"*": {xFresh(), xFresh()}})
	x.setAgentEnv("ABTEST_FAKE_BODIES="+string(bodies), "AGENTBUS_TEST_UNKEPT_HISTORY=1")
	agent := map[string]any{"home": "person", "mode": "direct", "name": "Caller", "harness": "claude", "access": access}
	if access == "openrouter" {
		agent["model"], agent["key_env"] = "claude-x", "AB_TEST_OR_KEY"
		x.setModelKey("openrouter", "sk-or-v1-FAKE-CONTROL-KEY-0123456789")
	}
	c := newReadCounter(t, x.base)
	x.addRunnerVia(c.srv.URL, "far", t.TempDir())
	fs := x.folders()
	code, raw := x.post("/api/v0/agents", packagestest.Fields(agent))
	var ag struct{ ID string }
	if code/100 != 2 || json.Unmarshal(raw, &ag) != nil {
		t.Fatalf("the agent: %d %s", code, raw)
	}
	run := func(body map[string]any) (session, turn string) {
		t.Helper()
		body["agent"] = ag.ID
		code, st := x.startTurnX(body)
		if code/100 != 2 || st.Turn == "" {
			t.Fatalf("start: %d %+v", code, st)
		}
		waitFor(t, "the turn ended", func() bool { s := x.turnState(st.Turn); return s == "completed" || s == "failed" })
		if s := x.turnState(st.Turn); s != "completed" {
			t.Fatalf("the turn %v ended %s", body["prompt"], s)
		}
		return st.Session, st.Turn
	}
	session, _ := run(map[string]any{"prompt": "remember the word kiwi", "folder_ref": fs[0].Ref, "machine": fs[0].Machine})

	c.take()
	_, turn := run(map[string]any{"prompt": "which word?", "session": session})
	reads, n := c.take()
	got, rawTurn := x.turnSteps(turn)
	t.Logf("turn 2: %d reads, %d bytes: %s", reads, n, rawTurn)
	start, ok := stepNamed(got.StartSteps, event.StepHistory)
	if !ok || start.Reads < 1 {
		t.Fatalf("turn 2's start steps %+v: want a history step with its reads", got.StartSteps)
	}
	call, ok := stepNamed(got.CallSteps, event.StepHistory)
	if !ok || call.Reads < 1 || call.Bytes < 1 || len(got.CallSteps) != 1 {
		t.Fatalf("turn 2's first call's steps %+v: want one history step with its reads", got.CallSteps)
	}
	if start.Reads+call.Reads != int64(reads) || start.Bytes+call.Bytes != int64(n) {
		t.Fatalf("the steps name %d+%d reads of %d+%d bytes, the runner made %d of %d", start.Reads, call.Reads, start.Bytes, call.Bytes, reads, n)
	}
	// Each of its two calls is in control's record once, and only the first
	// carries steps.
	_, b := x.get("/api/v0/sessions/" + session + "/events")
	var evs struct {
		Events []event.Event `json:"events"`
	}
	if json.Unmarshal(b, &evs) != nil {
		t.Fatalf("events: %s", b)
	}
	var calls []event.Event
	for _, e := range evs.Events {
		if e.Turn == turn && e.Kind == event.ModelRequested {
			calls = append(calls, e)
		}
	}
	if len(calls) != 2 || calls[0].Exchange == calls[1].Exchange || len(calls[0].Steps) != 1 || calls[1].Steps != nil {
		t.Fatalf("turn 2's calls in the record: %+v; want two, the first with its step", calls)
	}
	if got := v.with("which word?"); len(got) == 0 || !strings.Contains(got[0], "remember the word kiwi") {
		t.Fatal("turn 2's call does not carry the first turn's history")
	}
	if got := v.ownHeaders(); len(got) != 0 {
		t.Fatalf("the vendor got AgentBus's own headers: %v", got)
	}
}
