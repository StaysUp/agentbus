package event

import "time"

// TurnStep is one wait AgentBus added to a turn before its agent's work went on,
// with its time (run.started: the runner's setup; model.requested: the runner's
// gateway preparing the call). The part that measured it reports it; no other
// part computes anything from it. Times and counts only: a step names no path,
// agent or text.
type TurnStep struct {
	Step  string `json:"step" doc:"What the wait was, one word of a fixed list. On run.started: wait, for other work on the runner's machine that the turn had to let finish first (an earlier attempt on the same copy, a removal of its agent's home, the sweep of ended turns' processes); history, for the session's earlier turns: what the runner still held of them sent to control, then read from control's record; home, for the turn's home folders: the session's own home, the turn's temp folder, the agent's own home and its sign-in, the home files; folder, for the folder the turn works in: finding or making it, and reading its AGENTS.md. On model.requested: history, own replay putting the session's earlier turns in front of the call. More words may come: read one you do not know as a step of its own."`
	MS    int64  `json:"ms" doc:"How long it took, in whole milliseconds, by the wall clock of the machine that measured it. Never below 0."`
	Reads int64  `json:"reads,omitempty" doc:"The reads of control's record the step made: one for each read control opened, a stream of a turn's record, of the session's turns or of their prompts each one. A stream cut on its way and read again counts each time. A read control refused before it began is not counted. Absent when it made none, as a step that reads no record never does."`
	Bytes int64  `json:"bytes,omitempty" doc:"The bytes of those reads that arrived, of a stream cut on its way too. Absent with reads."`
}

// The steps, in fixed words (TurnStep.Step).
const (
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
