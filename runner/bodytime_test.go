package runner

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/staysup/agentbus/blobs"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/testwait"
)

// answer is a control that reads each call whole and gives it one status. It
// notes when the last one's time would have run out.
type answer struct {
	status int
	until  time.Time
}

func (a *answer) RoundTrip(r *http.Request) (*http.Response, error) {
	a.until, _ = r.Context().Deadline()
	_, err := io.Copy(io.Discard, r.Body)
	return &http.Response{StatusCode: a.status, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, err
}

// attemptOver is an attempt whose calls go over rt with limit for a small one.
// No test waits a limit out: each reads it, or gives none.
func attemptOver(rt http.RoundTripper, limit time.Duration) *attempt {
	short := &http.Client{Transport: rt}
	short.Timeout = limit
	return &attempt{r: &Runner{cfg: Config{Queue: "http://control.invalid"}, short: short}, a: queue.Attempt{ID: "a", Number: 1}}
}

// text is a JSON string that makes a body of n bytes and a few more.
func text(n int) json.RawMessage {
	return json.RawMessage(`"` + strings.Repeat("a", n) + `"`)
}

// A call's time grows with its body. A record batch and a finish can be
// 2 MiB, which an uplink of 1 Mbit/s carries in 17 s: cut at the 10 s of
// every call, each was sent again from its start, and the turn never ended. A
// heartbeat keeps the 10 s, since it must not outlast a lease, and control
// waits longer for the largest than the runner does.
func TestACallsTimeGrowsWithItsBody(t *testing.T) {
	const limit = 10 * time.Second
	a := &answer{status: http.StatusOK}
	at := attemptOver(a, limit)
	for _, c := range []struct {
		op   string
		body any
		want time.Duration
	}{
		{"heartbeat", jobs.AttemptCall{Number: 1}, limit},
		{"record", jobs.RecordBatch{Number: 1, Events: []json.RawMessage{text(MaxRecordBatch)}}, limit + 192*time.Second},
		{"finish", jobs.Finishing(1, queue.Finish{Status: queue.Finished, Result: text(jobs.MaxBody)}), limit + 256*time.Second},
	} {
		from := time.Now()
		status, err := at.post(context.Background(), c.op, c.body, nil, nil)
		to := time.Now()
		if err != nil || status != http.StatusOK {
			t.Fatalf("%s: %d, %v", c.op, status, err)
		}
		// The body's other fields add a few milliseconds.
		if a.until.Before(from.Add(c.want)) || a.until.After(to.Add(c.want+time.Second)) {
			t.Errorf("a %s may take until %v, want %v after %v", c.op, a.until, c.want, from)
		}
		if c.want >= jobs.BodyWait {
			t.Errorf("a %s may take %v, and control waits %v for it", c.op, c.want, jobs.BodyWait)
		}
	}
}

// A 408 says the call was cut off on its way, so nothing decided it: it is no
// answer, and the call is sent again. Any other refusal is control's answer.
func TestACallCutOffIsNoAnswer(t *testing.T) {
	for status, want := range map[int]error{http.StatusRequestTimeout: errTimedOut, http.StatusBadRequest: nil} {
		if _, err := attemptOver(&answer{status: status}, 0).post(context.Background(), "finish", jobs.FinishCall{Number: 1}, nil, nil); !errors.Is(err, want) {
			t.Errorf("a finish answered %d: %v, want %v", status, err, want)
		}
	}
}

// A finish that is cut off every time, as by a proxy whose limit the link
// cannot meet, is given up after maxRefusedSends, so its turn ends.
func TestAFinishCutOffEveryTimeIsGivenUp(t *testing.T) {
	at := attemptOver(&answer{status: http.StatusRequestTimeout}, 0)
	at.r.cfg.Logf = t.Logf
	for try := 1; try <= maxRefusedSends; try++ {
		if stop := at.sendFinish(context.Background(), queue.Finish{Status: queue.Finished}); stop != (try == maxRefusedSends) {
			t.Fatalf("sent no more after %d tries cut off: %v, want it after %d", try, stop, maxRefusedSends)
		}
	}
}

// A finish given up that way was never answered, and control may still hold
// its attempt: the turn's end stays kept for the next runner (pending.go,
// lease.go). Control ends the turn on its own clock.
func TestAFinishCutOffEveryTimeKeepsItsEnd(t *testing.T) {
	var finishes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/finish") {
			finishes.Add(1)
			w.WriteHeader(http.StatusRequestTimeout)
		}
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	r := &Runner{cfg: Config{Queue: srv.URL, Finishes: t.TempDir(), Logf: t.Logf}, short: srv.Client(), token: "tok"}
	at := &attempt{r: r, job: queue.Job{ID: "job_1", Kind: queue.KindTurn, Turn: "t_1"}, session: "s1"}
	at.a.ID, at.a.Number = "att_1", 1
	// The tries before the last, and the waits between them, are the test above's.
	at.cutFinishes = maxRefusedSends - 1
	at.finish(context.Background(), queue.Finish{Status: queue.Finished, Session: "s1"})
	if n := finishes.Load(); n != 1 {
		t.Fatalf("the finish was sent %d times after its last cut-off, want 1", n)
	}
	if _, err := os.Stat(r.keptPath("att_1")); err != nil {
		t.Fatalf("a finish control never answered took the turn's end off the disk: %v", err)
	}
}

// deadLink carries no call, and says when one is on its way to a test that
// listens.
type deadLink struct{ sending chan struct{} }

func (d deadLink) RoundTrip(r *http.Request) (*http.Response, error) {
	select {
	case d.sending <- struct{}{}:
	case <-r.Context().Done():
	}
	<-r.Context().Done()
	return nil, r.Context().Err()
}

// A large call on a dead link does not hold up a runner told to stop. From
// then on the call has only a small one's time, here none, whether it was on
// its way or is sent later. The question which of a turn's files control lacks
// is such a call, made through the blob store.
func TestAStoppingRunnerDoesNotWaitOutALargeCall(t *testing.T) {
	for name, c := range map[string]struct {
		call func(*attempt) error
		want error
	}{
		"a record batch": {func(at *attempt) error {
			_, err := at.post(context.Background(), "record", jobs.RecordBatch{Number: 1, Events: []json.RawMessage{text(MaxRecordBatch)}}, nil, nil)
			return err
		}, errStopped},
		"the list of a turn's files": {func(at *attempt) error {
			_, err := at.r.cfg.BlobSink.Missing(context.Background(), []string{strings.Repeat("a", 64)})
			return err
		}, blobs.ErrUnreachable},
	} {
		t.Run(name, func(t *testing.T) {
			link := deadLink{make(chan struct{})}
			at := attemptOver(link, time.Nanosecond)
			at.r.UseBlobs(nil, blobs.Client{URL: at.r.cfg.Queue, HTTP: &http.Client{Transport: link}})
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			at.r.runCtx = ctx
			ended := make(chan error)
			go func() { ended <- c.call(at) }()
			testwait.Recv(t, "the call to be on its way", link.sending)
			stop()
			if err := testwait.Recv(t, "the call to end", ended); !errors.Is(err, c.want) {
				t.Fatalf("a call on its way at the stop ended with %v, want %v", err, c.want)
			}
			// Run is what tells the runner's calls of its stop. It may make
			// calls of its own on the way, as on a machine where a turn runs
			// (procsweep.go).
			at.r.runCtx = nil
			at.r.cfg.Logf = t.Logf
			at.r.Run(ctx)
			go func() { ended <- c.call(at) }()
			if err := testwait.Recv(t, "the later call to end", ended); !errors.Is(err, c.want) {
				t.Fatalf("a call after the stop ended with %v, want %v", err, c.want)
			}
		})
	}
}
