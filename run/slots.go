package run

import (
	"errors"
	"maps"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/staysup/agentbus/gateway"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/netjail"
)

// runs tracks the children the engine started.
type runs struct {
	mu       sync.Mutex
	stopping bool
	busy     map[string]bool // sessions with a turn starting or running
	live     map[*exec.Cmd]*liveTurn
	byTurn   map[string]*liveTurn // the same runs, by turn id, for Stop
	wg       sync.WaitGroup
	// Each run's end (ending): its grace period and where it logs.
	grace time.Duration
	logf  func(string, ...any)
}

// take marks session busy, or says why not: a session runs one turn at a
// time. How many sessions run at once is control's to count (queue/lanes.go).
func (rs *runs) take(session string) (int, string) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if rs.stopping {
		return http.StatusServiceUnavailable, "the service is stopping"
	}
	if rs.busy[session] {
		return http.StatusConflict, TurnRunning
	}
	if rs.busy == nil {
		rs.busy = map[string]bool{}
	}
	rs.busy[session] = true
	return 0, ""
}

// start starts cmd, the child of turn in session, with startCmd, in a slot
// already taken, unless the engine began stopping, and starts tracking its
// process tree. joined hears of each process in a session of its own the tree
// takes in, and file says where the tree is saved; either may be nil.
func (rs *runs) start(cmd *exec.Cmd, startCmd func() error, session, turn string, joined func(pid int), file func(root int, start int64) *treeFile) (int, string, *liveTurn) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if rs.stopping {
		return http.StatusServiceUnavailable, "the service is stopping", nil
	}
	if err := startCmd(); err != nil {
		var ne *netjail.Error
		if errors.As(err, &ne) {
			return http.StatusInternalServerError, ne.Error(), nil
		}
		return http.StatusInternalServerError, "the agent could not be started", nil
	}
	if rs.live == nil {
		rs.live = map[*exec.Cmd]*liveTurn{}
		rs.byTurn = map[string]*liveTurn{}
	}
	lt := &liveTurn{session: session, turn: turn, done: make(chan struct{}), why: map[string]bool{}}
	lt.end = newEnding(newProcTree(cmd.Process.Pid, joined, file), turn, "session="+session+" turn="+turn, rs.grace, rs.logf, lt.done)
	rs.live[cmd] = lt
	rs.byTurn[turn] = lt
	rs.wg.Add(1)
	return 0, "", lt
}

func (rs *runs) isStopping() bool {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.stopping
}

// release frees session; cmd is the child that held it, or nil if
// none started.
func (rs *runs) release(cmd *exec.Cmd, session string) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	delete(rs.busy, session)
	if cmd != nil {
		if lt := rs.live[cmd]; lt != nil {
			delete(rs.byTurn, lt.turn)
		}
		delete(rs.live, cmd)
		rs.wg.Done()
	}
}

// all is every run with a child.
func (rs *runs) all() []*liveTurn {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return slices.Collect(maps.Values(rs.live))
}

func (rs *runs) find(turn string) *liveTurn {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.byTurn[turn]
}

// liveTurn is a running turn's child, and how it ends.
type liveTurn struct {
	session, turn string
	end           *ending
	done          chan struct{} // closed once the child's own process exited

	mu     sync.Mutex
	exited bool            // the child's process exited: a stop comes too late
	why    map[string]bool // what began its end while it ran (endStop and the rest)
}

// begin begins the turn's end for why (ending.begin), once for each why. It
// says whether the child still ran; when it had exited it does nothing, as
// the turn is ending by itself. A turn a person stopped does not linger.
func (lt *liveTurn) begin(why string) (running bool) {
	lt.mu.Lock()
	if lt.exited {
		lt.mu.Unlock()
		return false
	}
	again := lt.why[why] || (why == endLingered && lt.why[endStop])
	if !again {
		lt.why[why] = true
	}
	lt.mu.Unlock()
	if !again {
		lt.end.begin(why)
	}
	return true
}

// exit marks the child's process exited, and says whether a stop came first,
// and whether the done grace ended it.
func (lt *liveTurn) exit() (stopped, lingered bool) {
	lt.mu.Lock()
	defer lt.mu.Unlock()
	if !lt.exited {
		lt.exited = true
		close(lt.done)
	}
	return lt.why[endStop], lt.why[endLingered]
}

// turnEnv is the child's environment: env, or the parent's when env is nil,
// with none of AgentBus's own variables from the runner's environment
// (AGENTBUS_*) and no GIT_* one (gitVar). The run sets the turn's own key
// (harness.ToolsKeyEnv) and control's address as its runner reaches it
// (harness.URLEnv, run.TurnURL) after; an earlier value of either in the
// runner's environment, such as a person's exported API key, never passes.
// A turn gets no PATH entry and no word of who asked in its environment: an
// agent reaches AgentBus through tools (0.6.12), and joins a path the API
// hands it, such as an integration's remote, to its address (2026-12-21). The run
// also sets the turn's tag (proctag) after: its own turn and workspace,
// never its runner's. A command line AgentBus runs gets no AGENTBUS_*
// variable but its tag (commandEnv).
func turnEnv(env, parent []string) []string {
	if env == nil {
		env = parent
	}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "AGENTBUS_") || gitVar(k) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

type turnKey struct{ session, turn string }

// turnRules are the live turns' command rules from permissions.toml — allow,
// ask, forbid, the unlisted default and any allow-once — for the gateway's
// guard to decide every shell command.
type turnRules struct {
	mu sync.Mutex
	m  map[turnKey]turnRule
}

// turnRule is one live turn's command rules, for the gateway to decide every
// shell command: allow (run), ask (held), forbid (refused) and allowOnce
// (command lines allowed once for this turn, from an earlier card). live marks
// the entry as a running turn, so the gateway holds a command on no list for a
// person; a turn not in the map is not guarded.
type turnRule struct {
	allow     []string
	ask       []string
	forbid    []string
	allowOnce []string
	live      bool
	// noHold: a Copy or Direct turn (settings.NoRules): forbid refuses, and
	// nothing waits for a person.
	noHold bool
	// replaced: the turn's harness's replacements, on any turn with the
	// tool server, guarded or not (replace).
	replaced []harness.Replacement
}

// set records a live turn's rules. Every live turn gets an entry, even with
// empty lists, so the gateway knows the turn is guarded and holds a command on
// no list for a person (noHold: runs it).
func (t *turnRules) set(session, turn string, allow, ask, forbid, allowOnce []string, noHold bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.m == nil {
		t.m = map[turnKey]turnRule{}
	}
	k := turnKey{session, turn}
	t.m[k] = turnRule{
		// The turn's replacements stay, whichever of set and replace came first.
		replaced:  t.m[k].replaced,
		allow:     append([]string(nil), allow...),
		ask:       append([]string(nil), ask...),
		forbid:    append([]string(nil), forbid...),
		allowOnce: append([]string(nil), allowOnce...),
		live:      true,
		noHold:    noHold,
	}
}

// replace records the replacements of a running turn with the tool server
// (harness.Info.Replacements), for the gateway to refuse whatever the turn's
// rules. A turn with none is left as it is.
func (t *turnRules) replace(session, turn string, rs []harness.Replacement) {
	if len(rs) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.m == nil {
		t.m = map[turnKey]turnRule{}
	}
	k := turnKey{session, turn}
	r := t.m[k]
	r.replaced = slices.Clone(rs)
	t.m[k] = r
}

func (t *turnRules) clear(session, turn string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.m, turnKey{session, turn})
}

func (t *turnRules) get(session, turn string) turnRule {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.m[turnKey{session, turn}]
}

// Forbid is the forbid list of a live turn, for the gateway's guard
// (gateway.Guard). A turn that is not live, or has none, gets nil.
func (e *Engine) Forbid(session, turn string) []string {
	return e.turnRules.get(session, turn).forbid
}

// Ask is the ask list of a live turn, for the gateway's guard: commands it
// holds until a person answers. A turn that is not live, or has none, gets nil.
func (e *Engine) Ask(session, turn string) []string {
	return e.turnRules.get(session, turn).ask
}

// Allow is the allow list of a live turn: commands that run without asking.
func (e *Engine) Allow(session, turn string) []string {
	return e.turnRules.get(session, turn).allow
}

// AllowOnce are the command lines a person allowed once for a live turn, from
// an earlier card. They run this turn only and are written to no settings.
func (e *Engine) AllowOnce(session, turn string) []string {
	return e.turnRules.get(session, turn).allowOnce
}

// Replaced are a running turn's replaced tools, for the gateway's guard
// (gateway.Guard). A turn without the tool server, or not running, gets nil.
func (e *Engine) Replaced(session, turn string) []harness.Replacement {
	return e.turnRules.get(session, turn).replaced
}

// Unlisted is the gateway's decision for a command of a live turn on none of
// its lists: Ask, so it is held for a person. A Copy or Direct turn waits for
// no one, and a turn that is not live is not guarded, so there a command on no
// list runs (Allow).
func (e *Engine) Unlisted(session, turn string) gateway.Decision {
	r := e.turnRules.get(session, turn)
	if !r.live || r.noHold {
		return gateway.Allow
	}
	return gateway.Ask
}
