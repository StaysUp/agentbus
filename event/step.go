package event

import (
	"regexp"
	"time"
)

// TurnStep is one wait AgentBus added to a turn before its agent's work went on,
// with its time (run.started: the runner's setup; model.requested: the runner's
// gateway preparing the call). The part that measured it reports it; no other
// part computes anything from it. Times and counts only: a step names no path,
// agent or text.
type TurnStep struct {
	Step  string `json:"step" doc:"What the wait was, one word of a fixed list. On run.started: start, for the runner telling control it starts the turn and control's answer, sent again until control answers; wait, for other work on the runner's machine that the turn had to let finish first (an earlier attempt on the same copy, a removal of its agent's home, the sweep of ended turns' processes); history, for the session's earlier turns: what the runner still held of them sent to control, then read from control's record; home, for the turn's home folders: the session's own home, the turn's temp folder, the agent's own home and its sign-in, the home files; folder, for the folder the turn works in: finding or making it, and reading its AGENTS.md. On model.requested: history, own replay putting the session's earlier turns in front of the call. More words may come, each of a-z and _, at most 32 bytes: read one you do not know as a step of its own."`
	MS    int64  `json:"ms" doc:"How long it took, in whole milliseconds, by the wall clock of the machine that measured it. Never below 0."`
	Reads int64  `json:"reads,omitempty" doc:"The reads of control's record the step made: one for each read control opened, a stream of a turn's record, of the session's turns or of their prompts each one. A stream cut on its way and read again counts each time. A read control refused before it began is not counted. Absent when it made none, as a step that reads no record never does."`
	Bytes int64  `json:"bytes,omitempty" doc:"The bytes of those reads that arrived, of a stream cut on its way too. Absent with reads."`
}

// The steps, in fixed words (TurnStep.Step).
const (
	StepStart   = "start"
	StepWait    = "wait"
	StepHistory = "history"
	StepHome    = "home"
	StepFolder  = "folder"
)

// StepOf is one step's record, by the one rule of what is left out: a step
// that took under a millisecond and read nothing of control's record is not
// recorded (ok false), so a start with nothing to wait for adds nothing. A
// wall clock can step back: a negative time counts as 0, never below.
func StepOf(step string, took time.Duration, reads, bytes int64) (s TurnStep, ok bool) {
	ms := max(0, took.Milliseconds())
	if ms == 0 && reads == 0 {
		return TurnStep{}, false
	}
	return TurnStep{Step: step, MS: ms, Reads: reads, Bytes: bytes}, true
}

// MaxSteps is the most steps one event carries: the five words of this
// release, with room for words a newer runner adds.
const MaxSteps = 8

// stepWord is the shape of a step's word: a fixed word, never a name, a
// path or text. A word of this shape that this control does not know, from
// a newer runner, is kept as it is: the API says to read it as a step of its
// own, and it changes nothing else of the turn.
var stepWord = regexp.MustCompile(`^[a-z][a-z_]{0,31}$`)

// CheckSteps says what is wrong with the steps a runner sent on an event of
// kind, or "": at most MaxSteps, only on the kinds that carry them, each word
// of stepWord's shape, no count below 0, and bytes only with reads. Control
// checks every way steps come in with it (jobs: a record batch, a finish),
// as it checks a load report (queue.LoadReport), and the wording is fixed.
func CheckSteps(kind Kind, steps []TurnStep) string {
	if len(steps) == 0 {
		return ""
	}
	if kind != RunStarted && kind != ModelRequested && kind != TurnEnded {
		return "steps are only on run.started, model.requested and turn.ended"
	}
	if len(steps) > MaxSteps {
		return "steps are at most 8"
	}
	for _, s := range steps {
		if !stepWord.MatchString(s.Step) {
			return "a step's word is a-z and _, at most 32 bytes"
		}
		if s.MS < 0 || s.Reads < 0 || s.Bytes < 0 {
			return "a step counts nothing below 0"
		}
		if s.Bytes > 0 && s.Reads == 0 {
			return "a step's bytes come with its reads"
		}
	}
	return ""
}
