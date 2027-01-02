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
// (#1040), for its turn.ended, and says each in the service log. The finish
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
