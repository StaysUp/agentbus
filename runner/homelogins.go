package runner

// The probe of agents' homes (DESIGN_login_folders L2, his decision 3,
// 2026-12-21): for each agent home this runner made that holds the config
// folder of a tool that can keep a login of its own there
// (harness.HomeLogin), the tool's own status command, run with its switch at
// the home (harness.ProbeHome). The result goes on the report as logins,
// beside the CLI rows, with each home's path and the tool's own line that
// signs it in (harness.HomeLoginLine). Control reads it and refuses a turn of
// that agent whose home reads signed out (jobs' loginOf). It never touches a
// home's login.
//
// It runs on a loop of its own, so a machine with
// many agent homes never makes the CLI probe late (harness.ProbeWorst).

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
)

// wantHomes keeps the homes control's answer to a take says to make, and its
// mark, and asks the probe loop to make and probe them now.
func (r *Runner) wantHomes(mark int64, homes []queue.WantedHome) {
	r.probeMu.Lock()
	r.agentsMark, r.wanted = mark, homes
	r.probeMu.Unlock()
	r.probeHomesNow()
}

// probeHomesNow asks the probe of agents' homes to probe at once.
func (r *Runner) probeHomesNow() {
	select {
	case r.homeKick <- struct{}{}:
	default:
	}
}

// homesMark is the mark of the homes this runner was last told of.
func (r *Runner) homesMark() *int64 {
	r.probeMu.Lock()
	defer r.probeMu.Unlock()
	mark := r.agentsMark
	return &mark
}

// makeHomes makes each wanted home that is not here yet, or that has no folder of
// its agent's tool, where that tool is installed, so a person can log it in before the agent's first turn. It is
// asked again before every probe, so a tool installed later gets its homes. It
// makes none past queue.MaxHomeLogins, all a report can carry: such an agent's
// first turn makes its own. The caller holds homesMu.
func (r *Runner) makeHomes() {
	r.probeMu.Lock()
	wanted := r.wanted
	r.probeMu.Unlock()
	_, dir := r.cfg.Engine.HomeFolders()
	if dir == "" || len(wanted) == 0 {
		return
	}
	entries, _ := os.ReadDir(dir) // none yet: the first home makes it
	n := len(entries)
	for _, w := range wanted {
		h, ok := harness.Get(w.Harness)
		if !ok || h.Info().HomeLogin == nil || r.goneAgents[w.Agent] {
			continue
		}
		home, there := r.cfg.Engine.AgentHome(w.Agent)
		if there {
			// An agent moved to another tool keeps its home, which has no
			// folder of the new tool yet.
			if _, err := os.Lstat(filepath.Join(home, h.Info().ConfigDir)); err == nil {
				continue
			}
		}
		if !there && n >= queue.MaxHomeLogins || !harness.Installed(h.Info(), r.cfg.LookPath) {
			continue
		}
		if why := r.cfg.Engine.MakeAgentHome(w.Agent, h.Info()); why != "" {
			r.cfg.Logf("runner.home_not_made agent=%s why=%q", w.Agent, why)
			continue
		}
		if !there {
			n++
		}
	}
}

// probeHomes reads the login of each agent home this runner made, at most
// queue.MaxHomeLogins rows, sorted by agent then harness. Like
// probeHarnesses, it leaves nothing of its commands running.
func (r *Runner) probeHomes(ctx context.Context) []queue.HomeLogin {
	_, dir := r.cfg.Engine.HomeFolders()
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	tag := probeTag()
	defer stopProbe(tag, probeGrace, r.cfg.Logf)
	environ := func() []string {
		base := os.Environ()
		if r.cfg.Environ != nil {
			base = r.cfg.Environ()
		}
		return probeEnv(base, tag)
	}
	// The PATH its turns' tools are started with, for the line the person runs.
	path := ""
	for _, kv := range environ() {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	var out []queue.HomeLogin
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || !run.SessionShape.MatchString(name) || !r.cfg.Engine.HomeMade(name, true) {
			continue
		}
		home := filepath.Join(dir, name)
		for _, h := range harness.All() {
			info := h.Info()
			if info.HomeLogin == nil {
				continue
			}
			fi, err := os.Lstat(filepath.Join(home, info.ConfigDir))
			if err != nil || !fi.IsDir() || fi.Mode()&fs.ModeSymlink != 0 {
				continue
			}
			if len(out) == queue.MaxHomeLogins || ctx.Err() != nil {
				return out
			}
			agent := ids.AgentID(name)
			// The home holds nothing of the person's login (UnlinkPerson,
			// held here on every probe),
			// so what the tool's status reads with every credential source
			// pinned is the home's own login.
			if err := r.cfg.Engine.UnlinkPerson(agent, info); err != nil {
				if r.cfg.Logf != nil {
					r.cfg.Logf("runner.home_links error=unremovable")
				}
				continue
			}
			// A tool pointed at the home by HOME alone (no ConfigEnv: agy)
			// finds no login Keychain there, so its login is a file or none:
			// with no file the home reads no without starting the tool
			// (finding 4, 2026-12-22).
			// Own is read before the tool is asked: control refuses a turn on a
			// login that was there and reads no (jobs' loginOf), so one made
			// while the tool answers must not read as one that ended.
			own := r.cfg.Engine.HoldsOwnLogin(agent, info)
			login := harness.LoginNo
			if info.ConfigEnv != "" || own {
				login = harness.ProbeHome(ctx, info, r.cfg.LookPath, environ, home)
			}
			// A home read signed in is kept as one with a login of its
			// own (run.AgentHomes.MarkSignedIn): on macOS no file shows
			// claude's, and a turn starts only on a home that has one.
			if login == harness.LoginYes {
				if err := r.cfg.Engine.MarkSignedIn(agent, info.Name); err != nil && r.cfg.Logf != nil {
					r.cfg.Logf("runner.home_login_record error=unwritable")
				}
			}
			// One a turn found ended reads no, as the machine's does
			// (endedLogins).
			ended := login != harness.LoginNo && r.cfg.Engine.LoginEnded(info, agent, nil)
			if ended {
				login = harness.LoginNo
			}
			out = append(out, queue.HomeLogin{Agent: agent, Harness: info.Name, Login: login, Ended: ended, Own: own || ended || login == harness.LoginYes,
				Home: home, Line: harness.HomeLoginLine(info, home, r.cfg.LookPath, path)})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Agent != out[j].Agent {
			return out[i].Agent < out[j].Agent
		}
		return out[i].Harness < out[j].Harness
	})
	return out
}

// homesLoop makes the homes control wants and probes agents' homes, now, every
// interval and when kicked (probeNow, wantHomes), and beats after each probe.
func (r *Runner) homesLoop(ctx context.Context) {
	r.every(ctx, r.homeKick, func() {
		r.homesMu.RLock() // no home is removed while a tool runs in it
		r.makeHomes()
		ls := r.probeHomes(ctx)
		r.homesMu.RUnlock()
		if ctx.Err() != nil {
			return
		}
		r.probeMu.Lock()
		r.homeLogins = ls
		r.homeProbes++
		r.probeMu.Unlock()
		// Sent though nothing changed: the beat marked homes probed is what
		// keeps these readings fresh on control (homes_reported), as the CLI
		// probe's beat keeps its rows.
		r.beat(ctx)
	})
}
