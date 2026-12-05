//go:build integration

package runner

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/run"
)

// noWork is a control with no job to hand out, that keeps the record it is
// sent.
type noWork struct{ fakeControl }

func (c *noWork) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasSuffix(r.URL.Path, "/record"):
		c.fakeControl.ServeHTTP(w, r)
	case strings.HasSuffix(r.URL.Path, "/take"):
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Write([]byte(`{}`))
	}
}

// The next runner's start is what sends a stopped runner's record: Run, with
// no job to take, drains the outbox it finds.
func TestOutboxDrainedWhenTheNextRunnerStarts(t *testing.T) {
	w := newOutboxWorld(t)
	first := w.runner(t, http.NotFoundHandler(), nil)
	at := ownAttempt(first)
	first.registerAttempt(at)
	first.openOutbox(at)
	w.record(t, "call-1")

	control := &noWork{fakeControl{events: map[string]bool{}}}
	second := w.runner(t, control, nil)
	second.cfg.HTTP = second.short
	eng, err := run.New(run.Config{Store: w.st, BaseURL: "http://127.0.0.1:1", RunGrace: time.Second,
		Wire: func(string, string, run.Access) (run.Launch, error) { return run.Launch{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	second.cfg.Engine = eng
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { second.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	for deadline := time.Now().Add(5 * time.Second); w.entries(t) != 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the next runner's start did not send the stopped runner's record")
		}
	}
	control.mu.Lock()
	defer control.mu.Unlock()
	if !control.events["call-1"] {
		t.Fatal("the call is not in control's record")
	}
}

// A retiring runner's outbox sender stops with its take loops, so Run ends
// once its jobs did; what it did not send stays on disk for the next runner
// (CodeRabbit, 2026-12-03: Run waited on the sender until ctx ended).
func TestOutboxSenderStopsWhenTheRunnerRetires(t *testing.T) {
	w := newOutboxWorld(t)
	r := w.runner(t, http.NotFoundHandler(), nil)
	retire := make(chan struct{})
	r.cfg.Retire = retire
	var wg sync.WaitGroup
	r.sendOutbox(context.Background(), &wg)
	close(retire)
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the outbox sender did not stop when the runner retired")
	}
}

// A runner that retires stops sending in the middle of a pass, not after
// it: a control that holds each batch would otherwise keep it for the whole
// outbox (Codex t_fe74a2e9e4eb62cb).
func TestOutboxSenderStopsMidPassWhenTheRunnerRetires(t *testing.T) {
	w := newOutboxWorld(t)
	const n = 10
	for i := range n {
		first := w.awayRunner(t)
		at := ownAttempt(first)
		at.a.ID = fmt.Sprintf("att_%d", i)
		first.registerAttempt(at)
		if why := first.openOutbox(at); why != "" {
			t.Fatal(why)
		}
	}
	w.record(t, "call-1")
	// Each batch takes control half a second to answer, so a whole pass
	// takes five.
	asked := make(chan struct{}, n)
	r := w.runner(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		asked <- struct{}{}
		time.Sleep(500 * time.Millisecond)
		w.WriteHeader(http.StatusServiceUnavailable)
	}), nil)
	retire := make(chan struct{})
	r.cfg.Retire = retire
	var wg sync.WaitGroup
	r.sendOutbox(context.Background(), &wg)
	<-asked
	close(retire)
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the outbox sender finished its pass before it stopped for the retiring runner")
	}
	if got := w.entries(t); got != n {
		t.Fatalf("%d attempts in the outbox after the runner retired, want all %d kept", got, n)
	}
}
