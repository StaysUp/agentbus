package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
)

// A take control refuses is logged with control's own reason, not the status
// alone: a runner of another protocol version reads from the line that both
// sides must run the same release, which is what control's refusal says.
func TestTakeRefusalReasonIsLogged(t *testing.T) {
	why := newerRefusal() // an older control's is said another way (oldcontrol.go)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v0/runner/take" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(jobs.ReplyHeader, jobs.ReplyControl)
		w.WriteHeader(http.StatusBadRequest)
		if err := json.NewEncoder(w).Encode(jobs.JobError{Error: why}); err != nil {
			t.Error(err)
		}
	}))
	defer srv.Close()

	var mu sync.Mutex
	var lines []string
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	r := &Runner{cfg: Config{Queue: srv.URL, HTTP: srv.Client(), Logf: func(f string, a ...any) {
		mu.Lock()
		lines = append(lines, fmt.Sprintf(f, a...))
		mu.Unlock()
		// The refused take logged is the one the test reads: the loop's
		// next take is not made.
		stop()
	}}, token: "a runner's token"}
	r.loop(ctx, queue.LaneInteractive, func(queue.Job, queue.Attempt) {
		t.Error("a refused take handed out a job")
	})

	mu.Lock()
	defer mu.Unlock()
	if len(lines) != 1 {
		t.Fatalf("%d lines logged, want 1: %q", len(lines), lines)
	}
	if want := "control at " + srv.URL + " answered 400 to a take: " + why + "; retrying in 1s"; lines[0] != want {
		t.Fatalf("logged %q, want %q", lines[0], want)
	}
}

// A take control refuses with no reason in the reply keeps the line the
// runner logged before this change: the status, and no invented words.
func TestTakeRefusalWithNoReason(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(jobs.ReplyHeader, jobs.ReplyControl)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()

	var mu sync.Mutex
	var lines []string
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	r := &Runner{cfg: Config{Queue: srv.URL, HTTP: srv.Client(), Logf: func(f string, a ...any) {
		mu.Lock()
		lines = append(lines, fmt.Sprintf(f, a...))
		mu.Unlock()
		// The refused take logged is the one the test reads: the loop's
		// next take is not made.
		stop()
	}}, token: "a runner's token"}
	r.loop(ctx, queue.LaneInteractive, func(queue.Job, queue.Attempt) {
		t.Error("a refused take handed out a job")
	})

	mu.Lock()
	defer mu.Unlock()
	if len(lines) != 1 {
		t.Fatalf("%d lines logged, want 1: %q", len(lines), lines)
	}
	if want := "control at " + srv.URL + " answered 400 to a take; retrying in 1s"; lines[0] != want {
		t.Fatalf("logged %q, want %q", lines[0], want)
	}
}
