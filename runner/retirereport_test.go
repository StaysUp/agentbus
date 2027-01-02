package runner

// A runner that retires has told control so before Run returns, whatever its
// takes did in that moment (#1046: each take ended by itself as the runner
// was told to retire, Run cut the report with the others, and control never
// held it).
//
// The tests that hold the runner's own report run in a synctest bubble:
// synctest.Wait returns once every goroutine of the runner waits for something
// only the test can give it, so the order is certain, and time in it is the
// bubble's own, never the wall clock's.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/testwait"
)

// reportControl is control for a runner's takes and reports, with no network:
// it holds every take until takes closes and then answers it with no job, and
// holds each report hold names until reports closes. A held call ends
// unanswered when its caller gives it up, as a hung control's does.
type reportControl struct {
	hold           func(*queue.Capabilities) bool
	takes, reports chan struct{}
	first          chan struct{} // closes as the first report arrives
	firstOnce      sync.Once

	mu   sync.Mutex
	gen  int64               // the newest generation it holds
	caps *queue.Capabilities // and that report
}

func (c *reportControl) RoundTrip(r *http.Request) (*http.Response, error) {
	// A call already given up reaches no control, as on a connection.
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	wait := func(ch chan struct{}) error {
		select {
		case <-ch:
			return nil
		case <-r.Context().Done():
			return r.Context().Err()
		}
	}
	answer := func(status int, body any) (*http.Response, error) {
		b, _ := json.Marshal(body)
		h := http.Header{}
		h.Set(jobs.ReplyHeader, jobs.ReplyControl)
		return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(string(b))), Request: r}, nil
	}
	switch {
	case strings.HasSuffix(r.URL.Path, "/runner/take"):
		if err := wait(c.takes); err != nil {
			return nil, err
		}
		return answer(http.StatusNoContent, nil)
	case strings.HasSuffix(r.URL.Path, "/runner/heartbeat"):
		var b jobs.RunnerBeat
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			return nil, err
		}
		c.firstOnce.Do(func() { close(c.first) })
		if b.Capabilities != nil && c.hold(b.Capabilities) {
			if err := wait(c.reports); err != nil {
				return nil, err
			}
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if b.Capabilities != nil {
			// As queue.RunnerBeat: a report is newer than the one held.
			if b.Generation <= c.gen {
				return answer(http.StatusConflict, map[string]any{"error": "stale", "generation": c.gen})
			}
			c.gen, c.caps = b.Generation, b.Capabilities
		}
		return answer(http.StatusOK, jobs.RunnerBeatReply{Protocol: jobs.ProtocolVersion})
	}
	return answer(http.StatusOK, map[string]any{})
}

// finishing is what control holds of the runner's finishing, nil for nothing.
func (c *reportControl) finishing() *queue.Finishing {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.caps == nil {
		return nil
	}
	return c.caps.Finishing
}

// idleEngine is the engine of a runner that runs no turn. Made outside the
// bubble, since its store's own goroutines outlive it.
func idleEngine(t *testing.T) *run.Engine {
	t.Helper()
	eng, err := run.New(run.Config{Store: newOutboxWorld(t).st, BaseURL: testwait.NoServer, ToolsFiles: t.TempDir(),
		TurnTempRoot: t.TempDir() + "/ab", TurnTempOwner: "test", RunGrace: time.Second,
		Wire: func(string, string, run.Access) (run.Launch, error) { return run.Launch{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	return eng
}

// retiringRun is a runner of control c in Run, its first report at
// control.
type retiringRun struct {
	retire chan struct{}
	stop   context.CancelFunc
	done   chan struct{}
}

func startRetiringRun(t *testing.T, c *reportControl, eng *run.Engine) *retiringRun {
	t.Helper()
	c.takes, c.reports, c.first = make(chan struct{}), make(chan struct{}), make(chan struct{})
	rr := &retiringRun{retire: make(chan struct{}), done: make(chan struct{})}
	client := controlClient(CallLimit)
	client.Transport = c
	r := &Runner{cfg: Config{Queue: "http://control", HTTP: client, Logf: t.Logf, Engine: eng, Retire: rr.retire,
		Environ: func() []string { return nil }}, token: "tok"}
	ctx, cancel := context.WithCancel(context.Background())
	rr.stop = cancel
	go func() { r.Run(ctx); close(rr.done) }()
	testwait.Recv(t, "the runner's first report", c.first)
	return rr
}

// left says Run has returned, once nothing of the runner can go on by itself.
// Called in a bubble.
func (rr *retiringRun) left() bool {
	synctest.Wait()
	select {
	case <-rr.done:
		return true
	default:
		return false
	}
}

func isFinishing(c *queue.Capabilities) bool  { return c.Finishing != nil }
func notFinishing(c *queue.Capabilities) bool { return c.Finishing == nil }

// Every take has ended by itself, and the report that the runner is finishing
// is still on its way. The runner leaves only once control holds it.
func TestRetiringRunnerReportsBeforeItLeaves(t *testing.T) {
	eng := idleEngine(t)
	synctest.Test(t, func(t *testing.T) {
		c := &reportControl{hold: isFinishing}
		rr := startRetiringRun(t, c, eng)
		defer rr.stop()
		synctest.Wait() // its takes are at control, and its first reports answered
		close(rr.retire)
		close(c.takes)
		rr.left() // the take loops have ended
		close(c.reports)
		<-rr.done
		if fin := c.finishing(); fin == nil || fin.Turns != 0 {
			t.Fatalf("the runner left, and control holds finishing %+v, want 0 turns", fin)
		}
	})
}

// The same, with an older report on its way that control never answers: the
// runner's last report waits behind it (beatMu), so it goes once Run cut the
// older one, and it is what control holds.
func TestRetiringRunnerReportsAfterAnOlderReport(t *testing.T) {
	c := &reportControl{hold: func(c *queue.Capabilities) bool { return !isFinishing(c) }}
	rr := startRetiringRun(t, c, idleEngine(t))
	defer rr.stop()
	close(rr.retire)
	close(c.takes)
	testwait.Recv(t, "the runner to leave", rr.done)
	if fin := c.finishing(); fin == nil || fin.Turns != 0 {
		t.Fatalf("the runner left, and control holds finishing %+v, want 0 turns", fin)
	}
}

// The runner's stop (a second signal, the limit) cuts a retiring runner's
// report: it leaves with no answer from control.
func TestStopCutsARetiringRunnersReport(t *testing.T) {
	eng := idleEngine(t)
	synctest.Test(t, func(t *testing.T) {
		c := &reportControl{hold: isFinishing}
		rr := startRetiringRun(t, c, eng)
		synctest.Wait()
		close(rr.retire)
		close(c.takes)
		if rr.left() {
			t.Fatal("the runner left while its report was on its way")
		}
		rr.stop()
		if !rr.left() {
			t.Fatal("the runner's stop did not end its report")
		}
	})
}

// A control that hangs holds an idle runner that retires for one call's limit:
// its takes under way and its report run to it side by side. Time is the
// bubble's.
func TestRetiringRunnerLeavesAControlThatHangs(t *testing.T) {
	eng := idleEngine(t)
	synctest.Test(t, func(t *testing.T) {
		rr := startRetiringRun(t, &reportControl{hold: isFinishing}, eng)
		defer rr.stop()
		synctest.Wait()
		told := time.Now()
		close(rr.retire)
		<-rr.done
		left := time.Now()
		// A report's body adds its own time at bodyRate: under a second here.
		if took := left.Sub(told); took < CallLimit || took > CallLimit+time.Second {
			t.Fatalf("the runner left %s after it was told to, want one call's %s", took, CallLimit)
		}
	})
}
