package run

// A walled turn's hint: what the turn may use instead, for an agent that just
// read a refusal of the system (item 8g of the 0.7.0 queue, his rule
// 2026-12-15). It is built once, when the turn's wall is, from the list the
// wall enforces (Config.WallWritable, which is wall.Spec.Writable), so the
// hint and the wall never disagree: one owner per fact. It is the same for
// every harness and every refusal, with no case per command.
//
// The engine only keeps it while the turn runs. When the gateway's own replay
// sees the system's refusal words in what the agent read since it last spoke
// (replay/refusals.go), the turn's runner gives it the hint as a note of its
// own (runner.Refused), at most once a turn, by the one note path there is.
// It is a help to the agent, not a guard: the words are matched in tool
// output, so a refusal that is not the wall's brings it too, and a refusal
// whose program printed other words brings none.

import (
	"strings"
	"sync"
)

// wallHints are the live walled turns' hints, by turn (WallHint).
type wallHints struct {
	mu sync.Mutex
	m  map[turnKey]string
}

func (h *wallHints) set(session, turn, text string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.m == nil {
		h.m = map[turnKey]string{}
	}
	h.m[turnKey{session, turn}] = text
}

func (h *wallHints) clear(session, turn string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.m, turnKey{session, turn})
}

func (h *wallHints) get(session, turn string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.m[turnKey{session, turn}]
}

// WallHint is what the live walled turn of session may use instead of what
// its wall refuses, as a note's text, for its runner to give it once its
// agent read a refusal. "" for a turn with no wall, or one not running here.
func (e *Engine) WallHint(session, turn string) string {
	return e.wallHints.get(session, turn)
}

// wallHint is the hint's text for turn: writable is the wall's allow-list,
// each path as the wall put it in (wall.Spec.Writable); tmp the turn's
// $TMPDIR as its environment holds it. Fixed words around those.
func wallHint(writable []string, tmp, turn string) string {
	var b strings.Builder
	b.WriteString("Something this turn ran was refused by the system (\"Operation not permitted\" or \"Read-only file system\"). " +
		"If it was this turn's wall, this is what the turn may use instead. This note comes once a turn.\n\n")
	b.WriteString("- Writes: the wall lets this turn write only these paths and what is below them; it refuses every other write:\n")
	for _, p := range writable {
		b.WriteString("  - " + p + "\n")
	}
	if tmp != "" {
		b.WriteString("- Temporary files go in $TMPDIR, which is " + tmp + ", never in /tmp or the system's temp folder. " +
			"Give mktemp a template there: mktemp \"$TMPDIR/x.XXXXXX\".\n")
	}
	b.WriteString("- Processes: the wall may refuse programs that list or inspect the machine's processes, such as ps and top. " +
		"This turn's own processes are at GET /api/v0/turns/" + turn + "/processes (call_api). " +
		"Facts about the whole machine come from an agent that can see them, such as one in a Direct session: ask it.")
	return b.String()
}
