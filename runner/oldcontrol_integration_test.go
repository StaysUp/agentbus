//go:build integration

package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/staysup/agentbus/jobs"
)

// goesBack answers the first n beats that pick chooses as 0.7.7 does, then
// hands every call to control.
type goesBack struct {
	n    int
	pick func(jobs.RunnerBeat) bool
	failOnce
}

func oldReply() *http.Response {
	return &http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{jobs.ReplyHeader: {jobs.ReplyControl}},
		Body: io.NopCloser(strings.NewReader(`{"error":"` + refusal077 + `"}`))}
}

func newGoesBack(n int, pick func(jobs.RunnerBeat) bool) *goesBack {
	g := &goesBack{n: n, pick: pick}
	g.fail = func(b jobs.RunnerBeat) (*http.Response, error) {
		if !g.pick(b) {
			return nil, nil
		}
		if g.n--; g.n < 0 {
			return nil, nil
		}
		return oldReply(), nil
	}
	return g
}

// RoundTrip lets failOnce fail more than once.
func (g *goesBack) RoundTrip(r *http.Request) (*http.Response, error) {
	g.done = false
	return g.failOnce.RoundTrip(r)
}

// A saved runner that starts on an older control waits for it, says so once,
// and starts with the same identity once control is updated: whether control
// is older at its identity check or went back before its first report. Before,
// it stopped with "heartbeat answered 400".
func TestASavedRunnerWaitsForAnOlderControl(t *testing.T) {
	for name, pick := range map[string]func(jobs.RunnerBeat) bool{
		"identity check": func(b jobs.RunnerBeat) bool { return b.Generation == 0 },
		"first report":   func(b jobs.RunnerBeat) bool { return b.Generation != 0 },
	} {
		t.Run(name, func(t *testing.T) {
			cfg, _, rn := restartWorld(t)
			var said []string
			cfg.Say = func(f string, a ...any) { said = append(said, fmt.Sprintf(f, a...)) }
			cfg.HTTP = &http.Client{Transport: newGoesBack(2, pick)}
			r, err := Enroll(context.Background(), cfg)
			if err != nil {
				t.Fatalf("the runner did not start: %v", err)
			}
			if r.ID() != rn.ID || r.oldNow() != nil {
				t.Fatalf("started as %s with %v, want %s", r.ID(), r.oldNow(), rn.ID)
			}
			if len(said) != 1 || !strings.Contains(said[0], "older than this AgentBus: upgrade control first") {
				t.Fatalf("said %q, want the line once", said)
			}
		})
	}
}

// A refusal that is not an older control's ends the start as it always did,
// also right after a wait for an older one.
func TestAnotherRefusalAfterAnOlderControlEndsTheStart(t *testing.T) {
	for name, older := range map[string]func(jobs.RunnerBeat) bool{
		"older at the identity check": func(b jobs.RunnerBeat) bool { return b.Generation == 0 },
		"older at the first report":   func(b jobs.RunnerBeat) bool { return b.Generation != 0 },
	} {
		t.Run(name, func(t *testing.T) {
			cfg, _, _ := restartWorld(t)
			g := newGoesBack(1, older)
			first, others := g.fail, 0
			g.fail = func(b jobs.RunnerBeat) (*http.Response, error) {
				if resp, err := first(b); resp != nil || b.Generation == 0 {
					return resp, err
				}
				if others++; others > 3 {
					t.Error("the runner still waits after another refusal")
					return nil, nil // lets it start, so the test ends
				}
				resp := oldReply()
				resp.Body = io.NopCloser(strings.NewReader(`{"error":"generation must be 0 or more"}`))
				return resp, nil
			}
			cfg.HTTP = &http.Client{Transport: g}
			var old *OldControl
			if _, err := Enroll(context.Background(), cfg); err == nil || errors.As(err, &old) || !strings.Contains(err.Error(), "400") {
				t.Fatalf("the start ended with %v, want the refusal", err)
			}
		})
	}
}

// Up's built-in runner stops with the line, and one that is stopped while it
// waits ends.
func TestAStartOnAnOlderControlThatDoesNotWait(t *testing.T) {
	always := func(jobs.RunnerBeat) bool { return true }
	cfg, _, _ := restartWorld(t)
	cfg.Retire, cfg.GiveUp = make(chan struct{}), make(chan struct{})
	cfg.Say = func(f string, a ...any) { t.Errorf("up's runner said %q itself", fmt.Sprintf(f, a...)) }
	cfg.HTTP = &http.Client{Transport: newGoesBack(1, always)}
	var old *OldControl
	if _, err := Enroll(context.Background(), cfg); !errors.As(err, &old) {
		t.Fatalf("up's runner: %v, want the line", err)
	}

	cfg, _, _ = restartWorld(t)
	ctx, cancel := context.WithCancel(context.Background())
	cfg.Say = func(string, ...any) { cancel() }
	cfg.HTTP = &http.Client{Transport: newGoesBack(1<<30, always)}
	if _, err := Enroll(ctx, cfg); err == nil {
		t.Fatal("a runner stopped while it waited started")
	}
}
