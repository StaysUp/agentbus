//go:build integration

package runner

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/staysup/agentbus/harness"
)

// beatCounter counts the runner's beats, and hands every call on.
type beatCounter struct {
	beats atomic.Int32
	next  http.RoundTripper
}

func (b *beatCounter) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, "/api/v0/runner/heartbeat") {
		b.beats.Add(1)
	}
	return b.next.RoundTrip(r)
}

// A runner whose successor took the machine (handOver) sends no report
// again, even one that changed: the machine's row is the successor's now,
// and the old runner's report, finishing, would make it read finishing
// again, and every turn that waits say runner_finishing (#851, #880).
func TestARunnerWithASuccessorSendsNoReport(t *testing.T) {
	cfg, _, _ := restartWorld(t)
	tr := &beatCounter{next: http.DefaultTransport}
	cfg.HTTP = &http.Client{Transport: tr}
	r, err := Enroll(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	r.beatMu.Lock()
	r.succeeded.Store(true)
	r.beatMu.Unlock()
	before := tr.beats.Load()
	// Its report changed, as when its last turn ends.
	r.probeMu.Lock()
	r.probed = []harness.Report{{Name: "claude", Installed: true, Version: "9.9.9", Login: harness.LoginNo}}
	r.probes++
	r.probeMu.Unlock()
	if ok, _ := r.beat(context.Background()); !ok {
		t.Fatal("the beat of a runner with a successor did not read as done")
	}
	if n := tr.beats.Load() - before; n != 0 {
		t.Fatalf("a runner with a successor sent %d beats", n)
	}
}
