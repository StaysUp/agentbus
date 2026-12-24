package runner

// A turn's processes, for a processes job (queue.KindProcesses): the
// processes of this machine that carry the turn's tag (proctag.Turn), read
// as the process sweep reads them (proctag.List). The runner, not control,
// reads its machine. A process is listed only while it carries the tag, so
// a pid another process took is never listed as the turn's.

import (
	"encoding/json"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/staysup/agentbus/clock"
	"github.com/staysup/agentbus/proctag"
	"github.com/staysup/agentbus/queue"
)

// turnShape is a turn's id: t_ and 16 hex digits.
var turnShape = regexp.MustCompile(`^t_[0-9a-f]{16}$`)

// listTagged is proctag.List, or a stand-in in tests.
var listTagged = proctag.List

// processesWork answers a processes job of this machine.
func (r *Runner) processesWork(at *attempt) queue.Finish {
	refuse := func(msg string) queue.Finish {
		return queue.Finish{Status: queue.Failed, Reason: queue.ReasonSetup,
			Result: mustJSON(queue.Result{Refused: msg, Status: http.StatusConflict})}
	}
	if r.cfg.Folders == nil || at.job.Spec.Machine != r.cfg.Folders.Machine() {
		return refuse("this runner is not on the machine the job names")
	}
	turn := at.job.Spec.ProcessesOf
	if !turnShape.MatchString(turn) {
		return refuse("this processes job names no turn; ask again")
	}
	ps, err := listTagged()
	if err != nil {
		return refuse("this machine's processes cannot be read on its system")
	}
	l := TurnProcesses(ps, turn, clock.Now())
	return queue.Finish{Status: queue.Finished, Result: mustJSON(queue.Result{Processes: &l})}
}

// TurnProcesses is the processes of ps that carry turn's tag, oldest first,
// as of now: each command line cut at queue.MaxCommandBytes, at most
// queue.MaxProcesses, and at most queue.MaxProcessBytes of command lines in
// all as JSON strings (More says some were left out).
func TurnProcesses(ps []proctag.Proc, turn string, now time.Time) queue.ProcessList {
	var mine []proctag.Proc
	for _, p := range ps {
		if p.Of(turn) {
			mine = append(mine, p)
		}
	}
	sort.Slice(mine, func(i, j int) bool {
		if !mine[i].Started.Equal(mine[j].Started) {
			return mine[i].Started.Before(mine[j].Started)
		}
		return mine[i].PID < mine[j].PID
	})
	out := queue.ProcessList{Processes: []queue.TurnProcess{}}
	bytes := 0
	for _, p := range mine {
		cmd, cut := cutCommand(strings.Join(p.Args, " "), queue.MaxCommandBytes)
		// Counted as JSON writes it: a control character takes six bytes.
		enc, _ := json.Marshal(cmd)
		if len(out.Processes) == queue.MaxProcesses || bytes+len(enc) > queue.MaxProcessBytes {
			out.More = true
			break
		}
		bytes += len(enc)
		tp := queue.TurnProcess{PID: p.PID, Command: cmd, CommandCut: cut}
		if !p.Started.IsZero() {
			tp.Started = p.Started.UTC()
			tp.Seconds = max(0, int64(now.Sub(p.Started)/time.Second))
		}
		out.Processes = append(out.Processes, tp)
	}
	return out
}

// cutCommand is s, at most n bytes of it, cut on a character's start, and
// whether it was cut. Bytes that are not UTF-8 are made so, as JSON would.
func cutCommand(s string, n int) (string, bool) {
	s = strings.ToValidUTF8(s, "�")
	if len(s) <= n {
		return s, false
	}
	i := n
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i], true
}
