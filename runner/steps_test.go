package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/testwait"
)

// finishTaker is a control that keeps the body of each finish it is sent,
// and answers the runner's other calls as oneCallFails does.
type finishTaker struct {
	*oneCallFails
	mu     sync.Mutex
	bodies [][]byte
}

func (c *finishTaker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/finish") {
		b, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		c.bodies = append(c.bodies, b)
		c.mu.Unlock()
		r.Body = io.NopCloser(bytes.NewReader(b))
	}
	c.oneCallFails.ServeHTTP(w, r)
}

// A turn whose setup failed sends the steps it went through with its finish
// (#1033), for its turn.ended, and says each in the service log. The finish
// is read as a control of 0.8.2 reads it: its body strictly, as the
// FinishCall that release has (unchanged since), and its result, where the
// steps are, with fields that control does not know left unread.
func TestAFailedSetupSendsItsSteps(t *testing.T) {
	control := &finishTaker{oneCallFails: newOneCallFails("/never")}
	r, at := endWorld(t, control)
	var logs []string
	var mu sync.Mutex
	r.cfg.Logf = func(f string, a ...any) {
		mu.Lock()
		logs = append(logs, fmt.Sprintf(f, a...))
		mu.Unlock()
	}
	clk := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	at.steps = run.NewSteps(func() time.Time { return clk }, func() (int64, int64) { return 7, 700 })
	endWait := at.steps.Begin(event.StepWait)
	clk = clk.Add(5 * time.Millisecond)
	endWait()
	endHistory := at.steps.Begin(event.StepHistory)
	clk = clk.Add(61 * time.Second)
	endHistory()
	at.finish(context.Background(), queue.Finish{Status: queue.Failed, Reason: queue.ReasonSetup,
		Result: mustJSON(queue.Result{Refused: ErrControlRead.Error(), Status: http.StatusServiceUnavailable})})

	control.mu.Lock()
	defer control.mu.Unlock()
	if len(control.bodies) != 1 {
		t.Fatalf("control got %d finishes, want 1", len(control.bodies))
	}
	d := json.NewDecoder(bytes.NewReader(control.bodies[0]))
	d.DisallowUnknownFields()
	var f jobs.FinishCall
	if err := d.Decode(&f); err != nil {
		t.Fatalf("a control of 0.8.2 refuses the finish: %v: %s", err, control.bodies[0])
	}
	// What a control of 0.8.2 reads of the result, with no steps to read.
	var old struct {
		Refused string `json:"refused"`
		Status  int    `json:"status"`
	}
	if err := json.Unmarshal(f.Result, &old); err != nil || old.Refused != ErrControlRead.Error() || old.Status != http.StatusServiceUnavailable {
		t.Fatalf("the result as a control of 0.8.2 reads it: %+v %v", old, err)
	}
	res, err := queue.ReadResult(f.Result)
	want := []event.TurnStep{{Step: event.StepWait, MS: 5}, {Step: event.StepHistory, MS: 61000, Reads: 7, Bytes: 700}}
	if err != nil || fmt.Sprint(res.Steps) != fmt.Sprint(want) {
		t.Fatalf("the finish's steps %+v (%v), want %+v", res.Steps, err, want)
	}
	mu.Lock()
	all := strings.Join(logs, "\n")
	mu.Unlock()
	for _, line := range []string{"turn.step turn=t_1 step=wait ms=5", "turn.step turn=t_1 step=history ms=61000 reads=7 bytes=700"} {
		if !strings.Contains(all, line) {
			t.Errorf("the service log lacks %q:\n%s", line, all)
		}
	}
}

// A finish that is no failed setup, or of a turn that timed nothing, sends
// no steps.
func TestOnlyAFailedSetupSendsSteps(t *testing.T) {
	for name, f := range map[string]queue.Finish{
		"a turn that ran": {Status: queue.Finished, Result: []byte(`{"state":"finished"}`)},
		"a failed setup with nothing timed": {Status: queue.Failed, Reason: queue.ReasonSetup,
			Result: mustJSON(queue.Result{Refused: "x", Status: 400})},
	} {
		t.Run(name, func(t *testing.T) {
			control := &finishTaker{oneCallFails: newOneCallFails("/never")}
			_, at := endWorld(t, control)
			clk := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
			at.steps = run.NewSteps(func() time.Time { return clk }, nil)
			if f.Status == queue.Finished {
				end := at.steps.Begin(event.StepHistory)
				clk = clk.Add(time.Second)
				end()
			}
			at.finish(context.Background(), f)
			control.mu.Lock()
			defer control.mu.Unlock()
			if len(control.bodies) != 1 || strings.Contains(string(control.bodies[0]), "steps") {
				t.Fatalf("finishes %q, want one with no steps", control.bodies)
			}
		})
	}
}

// startControl answers an attempt's start after its clock moves on took, as
// a control that takes that long to answer, and keeps each finish.
type startControl struct {
	*finishTaker
	move func()
}

func (c *startControl) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/start") {
		c.move()
		markControl(w)
		json.NewEncoder(w).Encode(jobs.AttemptStarted{Attempt: queue.Attempt{ID: "att_1", Number: 1}})
		return
	}
	c.finishTaker.ServeHTTP(w, r)
}

// The start sent to control is the start's first step (#1033): a control
// that takes 2 s to answer it shows as a start step of 2 s, on the finish of
// a turn whose setup then fails (this runner has no scratch folder).
func TestTheStartSentToControlIsAStep(t *testing.T) {
	var mu sync.Mutex
	clk := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	now := func() time.Time { mu.Lock(); defer mu.Unlock(); return clk }
	control := &startControl{finishTaker: &finishTaker{oneCallFails: newOneCallFails("/never")}, move: func() {
		mu.Lock()
		clk = clk.Add(2 * time.Second)
		mu.Unlock()
	}}
	r, _ := endWorld(t, control)
	eng, err := run.New(run.Config{Store: newOutboxWorld(t).st, BaseURL: testwait.NoServer, ToolsFiles: t.TempDir(), Now: now,
		TurnTempRoot: t.TempDir() + "/ab", TurnTempOwner: "test", RunGrace: time.Second,
		Wire: func(string, string, run.Access) (run.Launch, error) { return run.Launch{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	r.cfg.Engine, r.clock = eng, noWait
	r.work(context.Background(), queue.Job{ID: "job_2", Kind: queue.KindTurn, Turn: "t_2", Session: "s_2",
		Spec: queue.Spec{Harness: "claude", Prompt: "hi", Scratch: "s_2", Workspace: "s_2"}}, queue.Attempt{ID: "att_1", Number: 1})
	control.mu.Lock()
	defer control.mu.Unlock()
	if len(control.bodies) != 1 {
		t.Fatalf("control got %d finishes, want 1", len(control.bodies))
	}
	var f jobs.FinishCall
	if err := json.Unmarshal(control.bodies[0], &f); err != nil || f.Reason != queue.ReasonSetup {
		t.Fatalf("the finish %s: %v, want a failed setup", control.bodies[0], err)
	}
	res, _ := queue.ReadResult(f.Result)
	if len(res.Steps) == 0 || res.Steps[0] != (event.TurnStep{Step: event.StepStart, MS: 2000}) {
		t.Fatalf("the finish's steps %+v, want a start step of 2000 ms first", res.Steps)
	}
}
