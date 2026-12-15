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
// scratch up) is this turn's too (proctag.Nested). It says how many processes
// it signalled.
func stopTagged(turn string, grace time.Duration) int {
	if turn == "" {
		return 0
	}
	return proctag.Stop(func(p proctag.Proc) bool { return p.Of(turn) }, grace)
}
