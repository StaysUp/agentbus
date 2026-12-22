package run

import (
	"time"

	"github.com/staysup/agentbus/proctag"
)

// stopTagged stops every process that carries turn's tag (proctag.Turn):
// SIGTERM, then SIGKILL after grace. It is the second half of a turn's end,
// after its tree (procTree.end): a process that left the tree, by setsid and
// the loss of its parent within one poll, still carries the tag. A process
// that cleared its own environment is the tree's to catch, which is why
// both run. A process of a turn run by an AgentBus this turn started (a
// scratch up) is this turn's too (proctag.Nested). What one of them starts
// while it is stopped is stopped too. It says how many processes it
// signalled, and how many still ran when it gave up (proctag.Stopped).
func stopTagged(turn string, grace time.Duration) proctag.Stopped {
	if turn == "" {
		return proctag.Stopped{}
	}
	return proctag.Stop(func(p proctag.Proc) bool { return p.Of(turn) }, grace)
}
