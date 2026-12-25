package run

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/staysup/agentbus/ids"
)

// SessionHome is where session's own home is on this machine, and whether one
// is there. It only reads.
func (e *Engine) SessionHome(session string) (dir string, there bool) {
	if e.cfg.Homes == "" || !SessionShape.MatchString(session) {
		return "", false
	}
	dir = filepath.Join(e.cfg.Homes, session)
	_, err := os.Lstat(dir)
	return dir, err == nil
}

// AgentHome is where agent's own home is on this machine, and whether one this
// runner made is there (AgentHomes.Own). It only reads.
func (e *Engine) AgentHome(agent ids.AgentID) (dir string, there bool) {
	if e.cfg.AgentHomes == "" || e.cfg.HomesMade == "" || !SessionShape.MatchString(string(agent)) {
		return "", false
	}
	dir, there, _ = e.homes().Own(agent)
	return dir, there
}

// RemoveAgentHome removes agent's own home, with everything in it, and the
// runner's records of it. The runner calls it for an agent the person removed,
// once no turn of it runs here (runner/reclaim.go), and for nothing else
// (runner.TestOnlyReclaimRemoves). A folder at the home's name that this runner
// did not make stays. The records go after the home, so a removal cut short
// leaves a home the next one still knows as its own.
func (e *Engine) RemoveAgentHome(agent ids.AgentID) error {
	if e.cfg.AgentHomes == "" || e.cfg.HomesMade == "" || !SessionShape.MatchString(string(agent)) {
		return nil
	}
	defer e.agentHomes.lock(agent)()
	dir, ok, planted := e.homes().Own(agent)
	if planted {
		return nil
	}
	if ok {
		if err := removeTree(dir); err != nil {
			return err
		}
	}
	rec := e.homes().Record(agent)
	ents, err := os.ReadDir(filepath.Dir(rec))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, ent := range ents {
		// Its record, and what the probe keeps of its sign-ins
		// (signInRecord). An agent id holds no dot.
		if n := ent.Name(); n == string(agent) || strings.HasPrefix(n, string(agent)+".") {
			if err := os.Remove(filepath.Join(filepath.Dir(rec), n)); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return nil
}
