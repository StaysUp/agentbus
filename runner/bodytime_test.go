package runner

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/testwait"
)

// oneStatus is a control that reads each call whole and gives it one status,
// with control's mark. It notes when the last one's time would have run out.
type oneStatus struct {
	status int
	until  time.Time
}

func (a *oneStatus) RoundTrip(r *http.Request) (*http.Response, error) {
	a.until, _ = r.Context().Deadline()
	_, err := io.Copy(io.Discard, r.Body)
	h := http.Header{}
	h.Set(jobs.ReplyHeader, jobs.ReplyControl)
	return &http.Response{StatusCode: a.status, Header: h, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, err
}

// attemptOver is an attempt whose calls go over rt with limit for a small one.
// No test waits a limit out: each reads it, or gives none.
func attemptOver(rt http.RoundTripper, limit time.Duration) *attempt {
	c := &http.Client{Transport: rt, Timeout: limit}
	return &attempt{r: &Runner{cfg: Config{Queue: "http://control.invalid", HTTP: c}}, a: queue.Attempt{ID: "a", Number: 1}}
}

// text is a JSON string that makes a body of n bytes and a few more.
func text(n int) json.RawMessage {
	return json.RawMessage(`"` + strings.Repeat("a", n) + `"`)
}

// A call's time grows with its body. A record batch and a finish can be
// 2 MiB, which an uplink of 1 Mbit/s carries in 17 s: cut at the 10 s of
// every call, each was sent again from its start, and the turn never ended. A
// heartbeat keeps its third of a lease, since it must not outlast one, and
// control waits longer for the largest than the runner does, at the runner's
// own limit for a call (CallLimit).
func TestACallsTimeGrowsWithItsBody(t *testing.T) {
	const limit = CallLimit
	a := &oneStatus{status: http.StatusOK}
	at := attemptOver(a, limit)
	for _, c := range []struct {
		op   string
		body any
		want time.Duration
	}{
		{"heartbeat", jobs.AttemptCall{Number: 1}, at.r.renewWithin()},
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

// A 408 of control's says the call was cut off on its way, so nothing decided
// it: it is no answer, and the call is sent again. Any other refusal is
// control's answer.
func TestACallCutOffIsNoAnswer(t *testing.T) {
	for status, want := range map[int]error{http.StatusRequestTimeout: errTimedOut, http.StatusBadRequest: nil} {
		st, err := attemptOver(&oneStatus{status: status}, 0).post(context.Background(), "finish", jobs.FinishCall{Number: 1}, nil, nil)
		if !errors.Is(err, want) {
			t.Errorf("a finish answered %d: %v, want %v", status, err, want)
		}
		if v := verdictOf(st, err); (v == heard) != (want == nil) {
			t.Errorf("a finish answered %d reads as verdict %d", status, v)
		}
	}
}

// A turn's end whose record batch or finish control cuts off every time (its
// 408), as on a link that cannot meet its limit, still ends, and gives up
// nothing control never read: the record stays in the outbox while the finish
// goes; a finish never taken keeps the turn's end on disk for the next
// runner, and control ends the attempt by its lease (pending.go, lease.go).
// Before, a 408 to a finish counted as control's answer, and the runner took
// the turn's end off the disk though control never had it.
func TestATurnsEndCutOffEveryTime(t *testing.T) {
	for _, c := range []struct {
		name, suffix string
		finished     bool
	}{
		{"the record", "/record", true},
		{"the finish", "/finish", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			control := newOneCallFails(c.suffix)
			control.refuse = func(w http.ResponseWriter) { controlFails(w, http.StatusRequestTimeout) }
			r, at := endWorld(t, control)
			at.finish(context.Background(), queue.Finish{Status: queue.Finished, Session: "s1", Result: []byte(`{"state":"finished"}`)})
			if n := control.fails.Load(); n < recordTries {
				t.Fatalf("the call was tried %d times, want at least %d", n, recordTries)
			}
			_, err := os.Stat(r.keptPath("att_1"))
			if c.finished {
				if n := control.finishes.Load(); n != 1 {
					t.Fatalf("control took %d finishes, want 1", n)
				}
				r.endOutbox(context.Background(), at)
				if d, _ := os.ReadDir(r.cfg.Outbox); len(d) != 1 {
					t.Fatalf("%d attempts in the outbox, want the turn's, its record cut off", len(d))
				}
				return
			}
			if n := control.finishes.Load(); n != 0 {
				t.Fatalf("control took %d finishes, want none", n)
			}
			if err != nil {
				t.Fatalf("a finish control never read took the turn's end off the disk: %v", err)
			}
		})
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
// its way or is sent later.
func TestAStoppingRunnerDoesNotWaitOutALargeCall(t *testing.T) {
	call := func(at *attempt) error {
		_, err := at.post(context.Background(), "record", jobs.RecordBatch{Number: 1, Events: []json.RawMessage{text(MaxRecordBatch)}}, nil, nil)
		return err
	}
	link := deadLink{make(chan struct{})}
	at := attemptOver(link, time.Nanosecond)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	at.r.runCtx = ctx
	ended := make(chan error)
	go func() { ended <- call(at) }()
	testwait.Recv(t, "the call to be on its way", link.sending)
	stop()
	if err := testwait.Recv(t, "the call to end", ended); !errors.Is(err, errStopped) {
		t.Fatalf("a call on its way at the stop ended with %v, want %v", err, errStopped)
	}
	// A call sent once the runner was told to stop (Run hands runCtx its
	// own ctx) has no more time than that either.
	go func() { ended <- call(at) }()
	if err := testwait.Recv(t, "the later call to end", ended); !errors.Is(err, errStopped) {
		t.Fatalf("a call after the stop ended with %v, want %v", err, errStopped)
	}
}
