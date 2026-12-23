package run

import (
	"syscall"
	"time"

	"github.com/staysup/agentbus/proctag"
)

// The tag's half of an end (ending). A process that left the tree, by setsid
// and the loss of its parent within one poll, still carries the turn's tag
// (proctag.Turn). A process that cleared its own environment is the tree's to
// catch, which is why both run. A process of a turn run by an AgentBus this
// turn started (a scratch up) is this turn's too (proctag.Nested).

// tagPoll is how often stopTagged reads the tagged processes again.
const tagPoll = 50 * time.Millisecond

// warnTagged sends SIGTERM to each process that carries the turn's tag and is
// not in its tree, once: the tree signals its own. It logs their pids before
// it signals them, and says how many tagged processes run, the tree's too.
// None when the processes cannot be read.
func (d *ending) warnTagged(killAt time.Time) (running int) {
	if d.turn == "" {
		return 0
	}
	d.tagMu.Lock()
	defer d.tagMu.Unlock()
	ps, err := proctag.List()
	if err != nil {
		return 0
	}
	var pids []int
	var found []proctag.Proc
	for _, p := range ps {
		if !p.Of(d.turn) {
			continue
		}
		running++
		if start, ok := d.warned[p.PID]; (ok && start == p.Start) || d.tree.has(p.PID) {
			continue
		}
		d.warned[p.PID] = p.Start
		pids, found = append(pids, p.PID), append(found, p)
	}
	if len(pids) > 0 {
		d.logf("run.term %s kill_at=%s pids=%s", d.who, logInstant(killAt), pidList(pids))
		for _, p := range found {
			_ = p.Signal(syscall.SIGTERM) // not to a process that took the pid since
		}
	}
	return running
}

// stopTagged waits until no process carries the turn's tag, and sends
// SIGKILL at killAt to every one that still does, also one started since. It
// logs how many the tag stopped, how many still ran when it gave up
// (proctag.Stopped), and killAt as due, when there were any.
func (d *ending) stopTagged(killAt time.Time) {
	stopped := map[int]int64{}
	left := 0
	for d.warnTagged(killAt) > 0 {
		if time.Until(killAt) <= 0 {
			left = proctag.Stop(func(p proctag.Proc) bool {
				if !p.Of(d.turn) {
					return false
				}
				stopped[p.PID] = p.Start
				return true
			}, 0).Left
			break
		}
		time.Sleep(tagPoll)
	}
	d.tagMu.Lock()
	for pid, start := range d.warned {
		stopped[pid] = start
	}
	d.tagMu.Unlock()
	if len(stopped) > 0 {
		d.logf("run.sweep %s stopped=%d left=%d due=%s", d.who, len(stopped), left, logInstant(killAt))
	}
}
