//go:build integration

package runner

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/testwait"
)

// A heartbeat whose reply control holds runs out at a third of the lease and
// is sent again, so a healthy turn's lease is renewed before it ends. (Codex's
// review, 2026-12-20: on the one client's limit, jobs.MaxWait + 15 s, past a
// 30 s lease, the loop waited on one held reply and the turn ended
// runner_lost.)
func TestHeldHeartbeatIsSentAgainWithinTheLease(t *testing.T) {
	var beats atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/heartbeat") {
			http.NotFound(w, r)
			return
		}
		if beats.Add(1) == 1 {
			<-release // control read it; its reply is held
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	// A lease of 30 ms: each renewal may take 10 ms, and the next is due
	// 5 ms on. The test's client has no limit of its own.
	r := &Runner{cfg: Config{Queue: srv.URL, HTTP: srv.Client(), Logf: t.Logf}, token: "tok",
		heartbeat: 5 * time.Millisecond, lease: 30 * time.Millisecond}
	at := &attempt{r: r, job: queue.Job{ID: "job_1"}, a: queue.Attempt{ID: "att_1", Number: 1},
		cancel: make(chan struct{}), stale: make(chan struct{})}
	done := make(chan struct{})
	ended := make(chan struct{})
	go func() { at.heartbeats(context.Background(), done); close(ended) }()
	t.Cleanup(func() { close(done); <-ended })
	testwait.Until(t, "a heartbeat sent again while the first one's reply is held", func() bool {
		return beats.Load() >= 2
	})
}
