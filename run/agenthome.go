package run

// The agent's own home (DESIGN_packages 16.3 to 16.5, 16.12). A turn of an
// agent whose home is "agent" (Request.AgentHome) runs its harness in a
// config folder of that agent's own on this machine: <AgentHomes>/<agent id>,
// made empty at the agent's first turn here and kept for every later turn of
// every session of it. Only the harness's switch moves (Info.ConfigEnv at
// <home>/<ConfigDir>); a harness with no such variable gets HOME there. The
// tool's login comes from the local login (inAgentHome): the person's login
// at its default place on this machine, reached, never copied. The runner
// never removes an agent's home
// (his answer 6, 2026-12-17), and it never uses a folder there it did not
// make (ownAgentHome).

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/homefiles"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/settings"
)

// agentHomesRecord is the folder in Config.HomesMade that holds the record
// of each agent's home the runner made, one file per agent id. Session ids
// are the service's own hex, so no session's record is ever named so.
const agentHomesRecord = "agents"

// Why a turn in its agent's own home did not start. Fixed wording.
const (
	noAgentHomes  = "this runner keeps no agents' homes, so a turn of an agent with its own home cannot start here"
	agentHomeGone = "the agent's home folder on this runner is there, but this runner did not make it, so it is not used and the turn did not start. " +
		"Move that folder out of the runner's work/homes/agents folder, and the agent's next turn makes a new one"
	agentHomeMade = "the agent's home folder could not be made, so the turn did not start"
	agentHomeLink = "the tool's login could not be reached from the agent's home, so the turn did not start"
)

// agentHomeRecord is the record of agent's home in HomesMade.
func (e *Engine) agentHomeRecord(agent ids.AgentID) string {
	return filepath.Join(e.cfg.HomesMade, agentHomesRecord, string(agent))
}

// ownAgentHome is agent's home in AgentHomes, whether it is one this runner
// made and may use (its record in HomesMade is a regular file, and the home
// a folder, not a link), and whether a name is there without being one
// (planted). A walled turn cannot make a name in AgentHomes (its writes are
// an allow-list, wall.Spec.Writable), but a Direct turn runs with no wall
// and can, so a folder there with no record is never used, and, unlike a
// session's, never removed: what is in a folder there may be an agent's
// (his answer 6, 2026-12-17).
func (e *Engine) ownAgentHome(agent ids.AgentID) (dir string, ok, planted bool) {
	dir = filepath.Join(e.cfg.AgentHomes, string(agent))
	fi, err := os.Lstat(dir)
	if err != nil {
		return dir, false, false
	}
	rec, err := os.Lstat(e.agentHomeRecord(agent))
	if err != nil || !rec.Mode().IsRegular() || !fi.IsDir() {
		return dir, false, true
	}
	return dir, true, false
}

// agentHomeLocks gives each agent's home one owner while it is looked at
// and made: two first turns of one agent, in two sessions at once, never see
// each other's half-made home (found in review 2026-12-17, 8 of 32 first
// turns at once were refused as planted). A lock in the engine is enough:
// the runner's store lock already lets one runner process use a runner
// folder, so this engine is the only maker of its homes.
type agentHomeLocks struct {
	mu sync.Mutex
	m  map[ids.AgentID]*sync.Mutex
}

// lock locks agent's home, and answers its unlock.
func (l *agentHomeLocks) lock(agent ids.AgentID) func() {
	l.mu.Lock()
	if l.m == nil {
		l.m = map[ids.AgentID]*sync.Mutex{}
	}
	m := l.m[agent]
	if m == nil {
		m = &sync.Mutex{}
		l.m[agent] = m
	}
	l.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// makeAgentHome is agent's home, made with its record when this runner has
// none yet. why, when set, is the turn's refusal. The folder is made first
// and its record after, under the agent's lock, so no other turn of the
// agent sees the folder before its record. The record is never written for
// a folder already there: a turn could have made that one. A make cut short
// between the two leaves a folder with no record, refused as planted, which
// the person moves (agentHomeGone).
//
// The caller holds the agent's lock (setUpAgentHome).
func (e *Engine) makeAgentHome(agent ids.AgentID) (dir, why string) {
	if e.cfg.AgentHomes == "" || e.cfg.HomesMade == "" || !SessionShape.MatchString(string(agent)) {
		return "", noAgentHomes
	}
	dir, ok, planted := e.ownAgentHome(agent)
	if ok {
		return dir, ""
	}
	if planted {
		return "", agentHomeGone
	}
	if err := os.MkdirAll(filepath.Join(e.cfg.HomesMade, agentHomesRecord), 0o700); err != nil {
		return "", agentHomeMade
	}
	if err := os.MkdirAll(e.cfg.AgentHomes, 0o700); err != nil {
		return "", agentHomeMade
	}
	// Mkdir, not MkdirAll: a name a turn made there since ownAgentHome
	// looked is refused, never used.
	if err := os.Mkdir(dir, 0o700); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return "", agentHomeGone
		}
		return "", agentHomeMade
	}
	// A new home's record lists no home_files yet (homefiles.CopyGrants).
	if err := homefiles.StartRecord(e.agentHomeRecord(agent)); err != nil {
		return "", agentHomeMade
	}
	return dir, ""
}

// agentHomeSet is what setUpAgentHome made: the home, the turn's env and
// whether HOME moved there; or why the turn did not start: why for the home
// or the login (fixed wording), grantsWhy for its home_files.
type agentHomeSet struct {
	dir, why, grantsWhy string
	env                 []string
	moved               bool
}

// setUpAgentHome makes agent's home when it has none, points a turn of h at
// it (inAgentHome), and, where HOME moves there, copies the home_files in
// with nothing in a harness's config folder (harness.InConfig). It holds the
// agent's lock throughout, so two first turns of one agent at once never
// see each other's half-made home, never race on the local login's links
// (found in review 2026-12-17: symlinkat "file exists"), and never write its
// home_files record at once.
func (e *Engine) setUpAgentHome(agent ids.AgentID, realHome string, h harness.Harness, env []string, ownLogin bool, homeFiles []string) agentHomeSet {
	defer e.agentHomes.lock(agent)()
	dir, why := e.makeAgentHome(agent)
	if why != "" {
		return agentHomeSet{why: why}
	}
	out, moved, err := inAgentHome(dir, realHome, h, env, ownLogin)
	if err != nil {
		return agentHomeSet{why: agentHomeLink}
	}
	if moved {
		if err := homefiles.CopyGrantsOutside(dir, e.agentHomeRecord(agent), e.UserHome(), homeFiles, settings.SignInFile, harness.InConfig); err != nil {
			return agentHomeSet{grantsWhy: err.Error()}
		}
	}
	return agentHomeSet{dir: dir, env: out, moved: moved}
}

// inAgentHome returns env with a turn of h pointed at home, its agent's own:
// h's ConfigEnv at its config folder there, or, for a harness with no
// ConfigEnv, HOME at home. On the tool's own login the turn gets the local
// login: the person's login at its default place under realHome, reached by
// h's LocalLoginEnv and LocalLoginLinks (and, when HOME moves, by its
// HomeLinks and the machine's links, machineHomeLinks). The home never
// learns where its login came from. movedHome says HOME is the agent's home.
// Every step in the home goes through an os.Root opened at it, so a link
// the agent left there never leads the runner out of it.
func inAgentHome(home, realHome string, h harness.Harness, env []string, ownLogin bool) (out []string, movedHome bool, err error) {
	i := h.Info()
	r, err := os.OpenRoot(home)
	if err != nil {
		return nil, false, err
	}
	defer r.Close()
	var set []string
	if i.ConfigEnv != "" {
		if err := r.MkdirAll(i.ConfigDir, 0o700); err != nil {
			return nil, false, err
		}
		set = append(set, i.ConfigEnv+"="+filepath.Join(home, i.ConfigDir))
		out = slices.Clone(env)
	} else {
		movedHome = true
		set = append(set, "HOME="+home)
		out = slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
			k, _, _ := strings.Cut(kv, "=")
			return slices.Contains(homeVars, k)
		})
	}
	if ownLogin {
		links := slices.Clone(i.LocalLoginLinks)
		if movedHome {
			links = append(append(links, i.HomeLinks...), machineHomeLinks...)
		}
		if len(links) > 0 {
			if !filepath.IsAbs(realHome) {
				return nil, movedHome, errors.New("run: no home to link from")
			}
			if err := linkIn(r, ".", realHome, links); err != nil {
				return nil, movedHome, err
			}
		}
		set = append(set, i.LocalLoginEnv...)
	}
	return setEnv(out, set), movedHome, nil
}

// agentHomeID is agent when the turn ran in its home (home set), for
// run.started's agent_home; "" when it ran in the person's config.
func agentHomeID(home string, agent ids.AgentID) ids.AgentID {
	if home == "" {
		return ""
	}
	return agent
}

// HomeFolders are where this engine keeps session homes and agents' homes,
// "" for a kind it keeps none of. The runner sizes them (runner/storage.go).
func (e *Engine) HomeFolders() (sessions, agents string) { return e.cfg.Homes, e.cfg.AgentHomes }

// HomeMade says the folder name in the session homes (agent false) or the
// agents' homes (agent true) is a home this runner made: its record in
// HomesMade is a regular file, as ownHome and ownAgentHome read it. It only
// reads, and removes nothing. With no HomesMade, every session home is one,
// as ownHome takes it, and no agent home is.
func (e *Engine) HomeMade(name string, agent bool) bool {
	if e.cfg.HomesMade == "" {
		return !agent
	}
	rec := filepath.Join(e.cfg.HomesMade, name)
	if agent {
		rec = filepath.Join(e.cfg.HomesMade, agentHomesRecord, name)
	}
	fi, err := os.Lstat(rec)
	return err == nil && fi.Mode().IsRegular()
}
