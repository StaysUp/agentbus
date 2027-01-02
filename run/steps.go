package run

import (
	"strconv"
	"time"

	"github.com/staysup/agentbus/event"
)

// Steps adds up the waits of one turn's start, by step (event.TurnStep): the
// runner times its own (waiting for other work, sending what it held,
// finding the folder), the engine its own (reading the history, the homes,
// the folder's own files), and run.started records them (List). A nil
// *Steps times nothing, for a start no runner measures.
//
// Only the attempt's own goroutine uses it, one step after another.
type Steps struct {
	now   func() time.Time
	reads func() (reads, bytes int64)
	took  map[string]time.Duration
}

// NewSteps is a Steps timed by now. reads answers the reads of control's
// record made for the turn so far and their bytes, which go on the history
// step; nil, as where nothing is read of control, puts none there.
func NewSteps(now func() time.Time, reads func() (reads, bytes int64)) *Steps {
	return &Steps{now: now, reads: reads, took: map[string]time.Duration{}}
}

// Now is the time a step begins, by the Steps' clock. The zero time for a
// nil Steps.
func (s *Steps) Now() time.Time {
	if s == nil {
		return time.Time{}
	}
	return s.now()
}

// Since adds the time from began to now to step. A wall clock that went
// back can make it less than nothing: the step's record counts that as 0
// (event.StepOf), the one rule that keeps a step from below 0.
func (s *Steps) Since(step string, began time.Time) {
	if s == nil {
		return
	}
	s.took[step] += s.now().Sub(began)
}

// Begin starts timing step, and end adds its time: once, however often it
// is called, so a deferred end covers a step left early and adds nothing
// after an end already called.
func (s *Steps) Begin(step string) (end func()) {
	if s == nil {
		return func() {}
	}
	began, done := s.now(), false
	return func() {
		if !done {
			done = true
			s.Since(step, began)
		}
	}
}

// stepOrder is the order steps are listed in, whatever order they were
// timed in.
var stepOrder = []string{event.StepStart, event.StepWait, event.StepHistory, event.StepHome, event.StepFolder}

// List is the steps as the record keeps them, in their fixed order, by
// event.StepOf's rule: nil for a nil Steps, and when nothing took time.
func (s *Steps) List() []event.TurnStep {
	if s == nil {
		return nil
	}
	var reads, bytes int64
	if s.reads != nil {
		reads, bytes = s.reads()
	}
	var out []event.TurnStep
	for _, name := range stepOrder {
		took, timed := s.took[name]
		var r, b int64
		if name == event.StepHistory {
			r, b = reads, bytes
		}
		if !timed && r == 0 {
			continue
		}
		if st, ok := event.StepOf(name, took, r, b); ok {
			out = append(out, st)
		}
	}
	return out
}

// LogSteps writes one service log line for each step of turn's start:
// turn.step turn=X step=Y ms=N, times and counts only.
func LogSteps(logf func(string, ...any), turn string, steps []event.TurnStep) {
	if logf == nil {
		return
	}
	for _, st := range steps {
		line := "turn.step turn=%s step=%s ms=%d"
		if st.Reads > 0 {
			line += " reads=" + strconv.FormatInt(st.Reads, 10) + " bytes=" + strconv.FormatInt(st.Bytes, 10)
		}
		logf(line, turn, st.Step, st.MS)
	}
}
