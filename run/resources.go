package run

import (
	"os"

	"github.com/staysup/agentbus/event"
)

// ResourcesOf is what a run's own processes used, read from its agent's
// process state once the engine waited for it: the one place a run's CPU
// time and peak memory are read (0.7.1, item 14). Control only reads what
// the runner recorded on run.ended.
//
// The OS counts the process it was asked to wait for together with every
// process under it that ended and was waited for by its own parent (wait4's
// rusage). A process still running when the agent exits, or one whose parent
// never waited for it, is not in it; nor is a run_command command, which the
// runner starts as a job of its own. CPU times are sums; the peak memory is
// the largest single process's, never a sum (peakMemory).
//
// Nil when there is no process state, as for a child that never started:
// unknown, never zero.
func ResourcesOf(ps *os.ProcessState) *event.Resources {
	if ps == nil {
		return nil
	}
	return &event.Resources{
		CPUUserMS:       ps.UserTime().Milliseconds(),
		CPUSystemMS:     ps.SystemTime().Milliseconds(),
		PeakMemoryBytes: peakMemory(ps),
	}
}
