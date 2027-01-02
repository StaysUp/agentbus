//go:build integration

package runner

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/proctag"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/testwait"
)

// sweptOnce begins the turn id TestOneSweepAtATime gives its process.
const sweptOnce = "t_sweptonce_"

// TestHoldsItsInput is no test: TestOneSweepAtATime starts it as a process with
// a turn's tags. It ends with its input.
func TestHoldsItsInput(t *testing.T) {
	if !strings.HasPrefix(os.Getenv(proctag.Turn), sweptOnce) {
		t.Skip("started by TestOneSweepAtATime only")
	}
	_, _ = os.Stdout.WriteString("up\n")
	_, _ = os.Stdin.Read(make([]byte, 1))
}

// TestOneSweepAtATime: turns that start together each sweep first, beside the
// sweep of each minute. Only one is ever inside, and one that waits for its
// go ends with its turn. (Review of #985, 2026-12-31.)
func TestOneSweepAtATime(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	own := rand.Text() // this run's, so no other run's process is taken for it
	turn := sweptOnce + own
	c := exec.Command(self, "-test.run=^TestHoldsItsInput$")
	c.Env = append(os.Environ(), proctag.Env(turn, "ws_"+own)...)
	in, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { in.Close(); _ = c.Wait() }()
	if _, err := out.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}

	// Control names no turn as ended: other turns' processes may run on this
	// machine now, and nothing of theirs may be stopped.
	asked, answer, over := make(chan []string), make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var a jobs.EndedAsk
		_ = json.NewDecoder(r.Body).Decode(&a)
		select {
		case asked <- a.Turns:
		case <-over:
			return
		}
		select {
		case <-answer:
		case <-over:
		}
		w.Header().Set(jobs.ReplyHeader, "1")
		_ = json.NewEncoder(w).Encode(jobs.EndedReply{})
	}))
	defer srv.Close()
	defer close(over) // a failed test leaves no question unanswered
	r := &Runner{cfg: Config{Engine: &run.Engine{}, Queue: srv.URL, HTTP: srv.Client(), Logf: t.Logf}, token: "tok"}

	first := make(chan verdict, 1)
	go func() { first <- r.sweepEnded(context.Background()) }()
	if turns := testwait.Recv(t, "the first sweep's question", asked); !slices.Contains(turns, turn) {
		t.Fatalf("the first sweep asked for %v", turns)
	}
	// It is inside now, and stays there until control answers.
	if len(r.sweeps.slot) != 1 {
		t.Fatal("a sweep waits for control and does not keep the next one out")
	}
	ctx, stop := context.WithCancel(context.Background())
	second := make(chan verdict, 1)
	go func() { second <- r.sweepEnded(ctx) }()
	stop()
	if v := testwait.Recv(t, "the stopped turn's sweep", second); v != noAnswer {
		t.Fatalf("a sweep whose turn was stopped answered %v", v)
	}
	third := make(chan verdict, 1)
	go func() { third <- r.sweepEnded(context.Background()) }()
	answer <- struct{}{}
	if v := testwait.Recv(t, "the first sweep", first); v != heard {
		t.Fatalf("the first sweep answered %v", v)
	}
	testwait.Recv(t, "the next sweep's question", asked)
	answer <- struct{}{}
	if v := testwait.Recv(t, "the next sweep", third); v != heard {
		t.Fatalf("the next sweep answered %v", v)
	}
}
