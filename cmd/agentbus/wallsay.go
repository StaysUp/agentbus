package main

import (
	"strconv"
	"strings"
	"time"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/wall"
)

// startWallSay has up say, where the person started it, what each online
// runner's wall probe found: that agents in the box cannot run on that
// machine and why, as soon as the runner reports it, and again when that
// changes. up probes nothing itself: it reads the report each runner sent to
// control (queue.Capabilities.Wall), the one GET /api/v0/runners lists and a
// refused turn quotes, each time the queue wakes. Before this, a source build
// with no srt learned it only from its first failed turn (#451): the built-in
// runner's own lines go to logs/runner.out, not to up's terminal. Control
// does not know which runner is up's own, so each line names its runner.
func (s *service) startWallSay(logf func(string, ...any)) {
	if s.queue == nil || logf == nil {
		return
	}
	stop := make(chan struct{})
	s.stopWallSay = func() { close(stop) }
	ch, cancel := s.queue.Notify()
	go func() {
		defer cancel()
		said := map[string]*queue.WallReport{}
		for {
			rs, err := s.queue.Runners(queue.DefaultTeam)
			if err == nil {
				for _, r := range rs {
					if r.Caps == nil || r.Caps.Wall == nil || time.Since(r.Seen) > queue.RunnerFresh {
						continue
					}
					for _, l := range wallSay(r.Name, said[r.ID], r.Caps.Wall) {
						logf("%s", l)
					}
					said[r.ID] = r.Caps.Wall
				}
			}
			select {
			case <-stop:
				return
			case <-ch:
			}
		}
	}()
}

// wallSay is what up says when the wall report of the runner named name
// moves from said (nil before the first) to w: the runner's own problem,
// word for word, when it is new; that they can start, when a
// problem it said is gone; and once, that its walls close Unix sockets.
// Nothing when nothing a person acts on changed.
func wallSay(name string, said, w *queue.WallReport) []string {
	var out []string
	switch {
	case w.Problem != "":
		if said == nil || said.Problem != w.Problem {
			out = append(out, "Agents that still have the box cannot run on "+name+": "+w.Problem+". Other agents do not need it")
		}
		return out
	case said != nil && said.Problem != "":
		out = append(out, "Agents that still have the box can run on "+name+" now")
	}
	if w.NoSockets && (said == nil || !said.NoSockets) {
		out = append(out, name+": "+wall.SocketsClosed)
	}
	return out
}

// boxSay is what up says at its start of the agents in list that still have the
// box, or their asker's: which, that it goes, and what to do instead. "" when none has it.
func boxSay(list []agents.Agent) string {
	var names []string
	for _, ag := range list {
		if ag.Box != policy.BoxNone {
			names = append(names, ag.Name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	const most = 5
	who := strings.Join(names[:min(len(names), most)], ", ")
	if more := len(names) - most; more > 0 {
		who += " and " + strconv.Itoa(more) + " more"
	}
	return "These agents still run in the box: " + who + ". The box goes in 0.7.9, and from then on they run without it. " +
		"What limits an agent is the machine it runs on, and what its key may do on control. " +
		"Work you do not trust belongs on a machine that holds none of your keys"
}
