package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/store"
)

// sameRelease ends control's refusal of a runner of another protocol
// (jobs.protocolWhy).
const sameRelease = "run the same agentbus release on both"

const (
	refusedMainTok   = "abm_REFUSED-MAIN"
	refusedEnrollTok = "abe_REFUSED-ENROLL"
)

// olderRunner is control as a runner one protocol behind meets it: control's
// own handler, with the protocol of each register and take lowered on the way
// in, which is what a runner of an older release sends. So the refusal and its
// words are control's own. takes counts the takes.
func olderRunner(control http.Handler, takes *atomic.Int32) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		take := strings.HasSuffix(r.URL.Path, "/runner/take")
		if take {
			takes.Add(1)
		}
		if take || strings.HasSuffix(r.URL.Path, "/runner/register") {
			var b map[string]json.RawMessage
			if json.NewDecoder(r.Body).Decode(&b) == nil {
				b["protocol"] = json.RawMessage(strconv.Itoa(jobs.ProtocolVersion - 1))
				nb, _ := json.Marshal(b)
				r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(nb)), int64(len(nb))
			}
		}
		control.ServeHTTP(w, r)
	})
}

// refusedControl is a control that takes this runner for one of an older
// release, and what a runner needs to enroll with it.
func refusedControl(t *testing.T, takes *atomic.Int32) (plane *httptest.Server, q *queue.Queue, cfg Config) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	eng, err := run.New(run.Config{Store: st, BaseURL: "http://127.0.0.1:1", RunGrace: time.Second,
		Wire: func(string, string, run.Access) (run.Launch, error) { return run.Launch{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	q, err = queue.Open(filepath.Join(dir, "jobs.db"), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	s, err := jobs.New(jobs.Config{Queue: q, Token: refusedMainTok, EnrollToken: refusedEnrollTok, Version: "0.7.0"})
	if err != nil {
		t.Fatal(err)
	}
	plane = httptest.NewServer(olderRunner(s, takes))
	t.Cleanup(func() {
		plane.Close()
		q.Close()
		st.Close()
	})
	return plane, q, Config{Queue: plane.URL, Capacity: 1, Version: "0.6.0", Engine: eng, Store: st,
		Workdir: filepath.Join(dir, "wt"), StateFile: filepath.Join(dir, "runner.state")}
}

// A runner signed in before control was upgraded starts: the heartbeat that
// checks its saved identity names no protocol. Control then refuses its first
// take, in plain words. The runner logs those words once, takes no more, and
// Run returns them. (Issue #142: it logged "answered 400 to a take; retrying
// in 30s" and took again, for as long as it ran.)
func TestRefusedTakeEndsTheRunnerWithControlsReason(t *testing.T) {
	var takes atomic.Int32
	_, q, cfg := refusedControl(t, &takes)
	tok := queue.NewID("abr_")
	rn, err := q.RegisterRunner(queue.DefaultTeam, "saved", nil, 1, queue.HashToken(tok), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveIdentity(cfg.StateFile, rn, tok, int64(50), int64(2000)); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var lines []string
	cfg.Name = "saved"
	cfg.Logf = func(f string, a ...any) {
		mu.Lock()
		lines = append(lines, fmt.Sprintf(f, a...))
		mu.Unlock()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, err := Enroll(ctx, cfg)
	if err != nil {
		t.Fatalf("the saved runner did not start: %v", err)
	}
	ended := make(chan error, 1)
	go func() { ended <- r.Run(ctx) }()
	select {
	case err = <-ended:
	case <-time.After(5 * time.Second):
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("the runner still takes after control refused it: %d takes sent, log %q", takes.Load(), lines)
	}
	if err == nil || !strings.Contains(err.Error(), sameRelease) {
		t.Fatalf("Run returned %v, want control's reason (%q)", err, sameRelease)
	}
	// One take a turn lane at most: none is sent again.
	if n := takes.Load(); n < 1 || n > 2 {
		t.Fatalf("%d takes sent, want 1 or 2", n)
	}
	mu.Lock()
	defer mu.Unlock()
	said := 0
	for _, l := range lines {
		if strings.Contains(l, "refused a take") && strings.Contains(l, sameRelease) {
			said++
		}
		if strings.Contains(l, "retrying") {
			t.Fatalf("the refusal was logged as an outage: %q", l)
		}
	}
	if said != 1 {
		t.Fatalf("control's reason was logged %d times, want once: %q", said, lines)
	}
}

// A runner with no saved identity enrolls, and control refuses the enroll in
// the same words: Enroll's error carries them. (Issue #142: "runner: enroll
// answered 400".)
func TestRefusedEnrollSaysControlsReason(t *testing.T) {
	var takes atomic.Int32
	_, _, cfg := refusedControl(t, &takes)
	cfg.Name, cfg.EnrollToken = "new", refusedEnrollTok
	_, err := Enroll(context.Background(), cfg)
	if err == nil || !strings.Contains(err.Error(), sameRelease) {
		t.Fatalf("Enroll returned %v, want control's reason (%q)", err, sameRelease)
	}
}

// A 400 that carries no reason is not control's refusal (a proxy between the
// two answers so): the runner tries again, as before.
func TestA400WithNoReasonIsTriedAgain(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()
	retrying := make(chan string, 16)
	r := &Runner{cfg: Config{Queue: srv.URL, HTTP: srv.Client(), Logf: func(f string, a ...any) {
		retrying <- fmt.Sprintf(f, a...)
	}}, refused: make(chan struct{}), token: "tok"}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		r.loop(ctx, queue.LaneInteractive, func(queue.Job, queue.Attempt) {})
		close(done)
	}()
	select {
	case l := <-retrying:
		if want := "control at " + srv.URL + " answered 400 to a take; retrying in 1s"; l != want {
			t.Fatalf("logged %q, want %q", l, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the runner did not log its retry")
	}
	select {
	case <-r.refused:
		t.Fatal("a 400 with no reason ended the runner's takes")
	default:
	}
	cancel()
	<-done
}

// Control's reason goes to a log as one line, whatever was sent.
func TestOneLine(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", ""},
		{"  run the same release on both \n", "run the same release on both"},
		{"first\r\nsecond\tthird", "first second third"},
		{"a\x1b[31mb\x00c", "a [31mb c"},
		{strings.Repeat("é", 400), strings.Repeat("é", 300)},
		{strings.Repeat("a", 299) + " b", strings.Repeat("a", 299)},
	} {
		if got := oneLine(tc.in); got != tc.want {
			t.Errorf("oneLine(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
