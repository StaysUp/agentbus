package run

// The agent's own home (DESIGN_packages 16.3 to 16.5, 16.12). A turn of an
// agent whose home is "agent" (Request.AgentHome) runs its harness in a
// config folder of that agent's own on this machine: <AgentHomes>/<agent id>,
// made empty at the agent's first turn here and kept for every later turn of
// every session of it. Only the harness's switch moves (Info.ConfigEnv at
// <home>/<ConfigDir>); a harness with no such variable gets HOME there. The
// tool's login is the home's own when control says so (Request.HomeLogin),
// from the runner's probe of the home (harness.ProbeHome); otherwise it comes from the
// local login (inAgentHome): the person's login at its default place on this
// machine, reached, never copied. An agent's home goes only when the person
// removes the agent (RemoveAgentHome, his 2026-12-22, which replaced answer 6
// of 2026-12-17), and the runner never uses a folder there it did not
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

// AgentHomes is where a runner keeps agents' homes on its machine: Dir
// holds each home, <Dir>/<agent id>, and Made the runner's records of the
// homes it made (Config.AgentHomes, Config.HomesMade). The engine makes a
// home at an agent's first turn here, and the runner's probe of homes
// reports the line that signs it in (harness.HomeLoginLine).
type AgentHomes struct{ Dir, Made string }

// Record is the record of agent's home in Made.
func (a AgentHomes) Record(agent ids.AgentID) string {
	return filepath.Join(a.Made, agentHomesRecord, string(agent))
}

// Own is agent's home in Dir, whether it is one this runner made and may
// use (its record in Made is a regular file, and the home a folder, not a
// link), and whether a name is there without being one (planted). A walled
// turn cannot make a name in Dir (its writes are an allow-list,
// wall.Spec.Writable), but a Direct turn runs with no wall and can, so a
// folder there with no record is never used, and, unlike a session's, never
// removed: what is in a folder there may be an agent's (his answer 6,
// 2026-12-17).
func (a AgentHomes) Own(agent ids.AgentID) (dir string, ok, planted bool) {
	dir = filepath.Join(a.Dir, string(agent))
	fi, err := os.Lstat(dir)
	if err != nil {
		return dir, false, false
	}
	rec, err := os.Lstat(a.Record(agent))
	if err != nil || !rec.Mode().IsRegular() || !fi.IsDir() {
		return dir, false, true
	}
	return dir, true, false
}

// Make is agent's home, made with its record when the runner has none yet.
// why, when set, is why not (fixed wording). The folder is made first and
// its record after, so no one holding the agent's lock (Lock) sees the
// folder before its record. The record is never written for a folder
// already there: a turn could have made that one. A make cut short between
// the two leaves a folder with no record, refused as planted, which the
// person moves (agentHomeGone).
//
// The caller holds the agent's lock (Lock).
func (a AgentHomes) Make(agent ids.AgentID) (dir, why string) {
	if a.Dir == "" || a.Made == "" || !SessionShape.MatchString(string(agent)) {
		return "", noAgentHomes
	}
	dir, ok, planted := a.Own(agent)
	if ok {
		return dir, ""
	}
	if planted {
		return "", agentHomeGone
	}
	if err := os.MkdirAll(filepath.Join(a.Made, agentHomesRecord), 0o700); err != nil {
		return "", agentHomeMade
	}
	if err := os.MkdirAll(a.Dir, 0o700); err != nil {
		return "", agentHomeMade
	}
	// Mkdir, not MkdirAll: a name a turn made there since Own looked is
	// refused, never used.
	if err := os.Mkdir(dir, 0o700); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return "", agentHomeGone
		}
		return "", agentHomeMade
	}
	// A new home's record lists no home_files yet (homefiles.CopyGrants).
	if err := homefiles.StartRecord(a.Record(agent)); err != nil {
		return "", agentHomeMade
	}
	return dir, ""
}

// signInRecord is the runner's record that its own probe once read agent's
// home signed in to harness here: <Made>/agents/<agent id>.<harness>.signed-in.
// A "." is in no agent id (SessionShape), so it is never a home's record.
// It is the runner's, outside the home, so the agent cannot write it.
func (a AgentHomes) signInRecord(agent ids.AgentID, harnessName string) string {
	return a.Record(agent) + "." + harnessName + ".signed-in"
}

// MarkSignedIn keeps the runner's record that its probe read agent's home
// signed in to harness here (harness.ProbeHome read yes). It holds no part
// of the login, only that the home had one of its own: on macOS claude keeps
// that login in the Keychain, which no file in the home shows, and this
// record is how a later "no" there is told from a home never signed in
// (HoldsOwnLogin). Nothing removes it but the home's own removal: a home
// once signed in is never put back on the person's login by the runner.
func (a AgentHomes) MarkSignedIn(agent ids.AgentID, harnessName string) error {
	p := a.signInRecord(agent, harnessName)
	if _, err := os.Lstat(p); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return os.WriteFile(p, nil, 0o600)
}

// HoldsOwnLogin says agent's home holds a login of its own for info's tool:
// the runner's probe once read it signed in here (MarkSignedIn), or a regular
// file is at one of the tool's login files in the home
// (harness.HomeLogin.Files), which a sign-in another way left. Whether such a
// file exists is all it asks; it never reads one. A link there is not
// counted: it is no login of the home's own, and AgentBus never makes one
// (borrowsLogin).
func (a AgentHomes) HoldsOwnLogin(agent ids.AgentID, info harness.Info) bool {
	if info.HomeLogin == nil {
		return false
	}
	if fi, err := os.Lstat(a.signInRecord(agent, info.Name)); err == nil && fi.Mode().IsRegular() {
		return true
	}
	dir, ok, _ := a.Own(agent)
	if !ok {
		return false
	}
	for _, f := range info.HomeLogin.Files {
		if fi, err := os.Lstat(filepath.Join(dir, f)); err == nil && fi.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// keychainsLink is the login Keychain's folder, relative to a home: on
// macOS a turn on the local login with HOME moved links it (machineHomeLinks).
const keychainsLink = "Library/Keychains"

// UnlinkPerson removes from agent's home every link to the person's login
// that a turn on the local login once made for info's tool there: its
// HomeLinks and the Keychains folder link, on every OS. The invariant, held
// on every turn and every probe of a home of a tool that keeps a login
// there (harness.HomeLogin): such a home holds no link to the person's
// login, or the probe would read the person's login as the home's, and a
// sign-in there would write through it (finding 1, 2026-12-22: agy homes
// made before agy kept a login of its own hold them). Only a symbolic link
// is removed, by its name in the home, through an os.Root at it: never a
// regular file, a folder, or the link's target. It returns the names it
// removed, relative to the home.
func (a AgentHomes) UnlinkPerson(agent ids.AgentID, info harness.Info) ([]string, error) {
	if info.HomeLogin == nil {
		return nil, nil
	}
	dir, ok, _ := a.Own(agent)
	if !ok {
		return nil, nil
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	var removed []string
	for _, l := range append(slices.Clone(info.HomeLinks), keychainsLink) {
		fi, err := r.Lstat(l)
		if err != nil || fi.Mode()&fs.ModeSymlink == 0 {
			continue
		}
		if err := r.Remove(l); err != nil {
			return removed, err
		}
		removed = append(removed, l)
	}
	return removed, nil
}

// UnlinkPerson is AgentHomes.UnlinkPerson on this engine's homes, each
// removal in the log (run.home_link_removed); the runner's probe calls it
// before it reads a home.
func (e *Engine) UnlinkPerson(agent ids.AgentID, info harness.Info) error {
	removed, err := e.homes().UnlinkPerson(agent, info)
	for _, l := range removed {
		e.logf("run.home_link_removed agent=%s harness=%s path=%q", agent, info.Name, l)
	}
	return err
}

// logf is cfg.Logf, when the engine has one.
func (e *Engine) logf(format string, args ...any) {
	if e.cfg.Logf != nil {
		e.cfg.Logf(format, args...)
	}
}

// HoldsOwnLogin is AgentHomes.HoldsOwnLogin on this engine's homes, for the
// runner's probe of them (runner/homelogins.go).
func (e *Engine) HoldsOwnLogin(agent ids.AgentID, info harness.Info) bool {
	return e.homes().HoldsOwnLogin(agent, info)
}

// MarkSignedIn is AgentHomes.MarkSignedIn on this engine's homes: the
// runner's probe calls it when it reads a home signed in.
func (e *Engine) MarkSignedIn(agent ids.AgentID, harnessName string) error {
	return e.homes().MarkSignedIn(agent, harnessName)
}

// homeLoginUnheard is why a turn did not start that control sent on the
// person's login while its agent's home holds a login of its own here
// (AgentHomes.HoldsOwnLogin): control decided before this runner's report
// of that login reached it, as right after the person signed it in. The runner
// cannot run it on the person's login without moving the agent off the
// account it was signed in to, and does not decide the login itself
// (run.Request.HomeLogin). Fixed wording.
const homeLoginUnheard = "this agent's own home holds its own login on this runner, which control had not heard of when it started the turn, so the turn did not start. Run it again: this runner reports that login within a minute"

// homes is the engine's AgentHomes.
func (e *Engine) homes() AgentHomes { return AgentHomes{Dir: e.cfg.AgentHomes, Made: e.cfg.HomesMade} }

// agentHomeRecord is the record of agent's home in HomesMade.
func (e *Engine) agentHomeRecord(agent ids.AgentID) string { return e.homes().Record(agent) }

// ownAgentHome is AgentHomes.Own.
func (e *Engine) ownAgentHome(agent ids.AgentID) (dir string, ok, planted bool) {
	return e.homes().Own(agent)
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

// makeAgentHome is AgentHomes.Make. The caller holds the agent's lock
// (setUpAgentHome).
func (e *Engine) makeAgentHome(agent ids.AgentID) (dir, why string) { return e.homes().Make(agent) }

// agentHomeSet is what setUpAgentHome made: the home, the turn's env,
// whether HOME moved there and whether the turn runs on the home's own
// login (homeLogin); or why the turn did not start: why for the home
// (fixed wording), loginWhy for its login, grantsWhy for its home_files.
type agentHomeSet struct {
	dir, why, grantsWhy, loginWhy string
	// signInWhy: the turn was sent on the home's login, of a tool whose
	// home is the only login it can use (harness.LocalLoginInHome false),
	// and the home holds none: the sentence names the line that signs it in.
	signInWhy        string
	env              []string
	moved, homeLogin bool
	// login, for a turn on the person's login whose tool reaches it by a
	// file (borrowsLogin), is the turn's own folder that stands in for the
	// tool's config folder (newLoginFolder). The turn removes it when it
	// ends; empty for every other turn.
	login toolsFolder
}

// borrowsLogin says a turn of info in its agent's own home (agentHome), on
// its tool's own login (own) but not the home's (home), reaches the
// person's login by a file (Info.LocalLoginLinks, codex's auth.json). Such
// a turn runs with its tool's config folder in a folder of its own for the
// turn (newLoginFolder), never in the agent's home: the agent's home holds
// nothing of the person's login, ever, so the line that signs it in and the
// runner's probe of it only ever see the home's own (review round 4,
// 2026-12-21). What it costs: the tool's own files of that turn (codex's
// sessions, history, logs) go with the folder, and the agent's own config
// in its home is not read on that turn. Its conversation goes on from
// AgentBus's record (own replay, or the earlier turns as text), never the
// vendor's resume, which went with the folder.
func borrowsLogin(info harness.Info, agentHome, own, home bool) bool {
	return agentHome && own && !home && len(info.LocalLoginLinks) > 0 && info.ConfigEnv != ""
}

// newLoginFolder makes a turn's own login folder at at (the place its tool
// files go: its walled session's temp folder, which every other turn's
// wall hides, or the runner's ToolsFiles): info's config folder in it, and
// each of info's LocalLoginLinks there as a link to the person's file at
// its default place under realHome. Nothing else of the person's.
func newLoginFolder(at toolsPlace, realHome string, info harness.Info) (toolsFolder, error) {
	if !filepath.IsAbs(realHome) {
		return toolsFolder{}, errors.New("run: no home to link from")
	}
	if at.base == "" {
		return toolsFolder{}, errors.New("run: no folder for the turn's own files")
	}
	if at.held == nil { // a folder of the runner's, by its path
		if err := os.MkdirAll(at.base, 0o700); err != nil {
			return toolsFolder{}, err
		}
	}
	f, err := newToolsFolder(at)
	if err != nil {
		return toolsFolder{}, err
	}
	// The folder is in the session's temp folder, which the turn writes: it
	// is opened through openSub, as the one opener of such a folder, then by
	// its name inside that root, never by its whole path (f.path), which a
	// link the turn put on the way would lead out of.
	sub, err := openUnder(f.base, f.held, f.sub, false)
	if err == nil {
		var r *os.Root
		if r, err = sub.OpenRoot(f.name); err == nil {
			if err = r.MkdirAll(info.ConfigDir, 0o700); err == nil {
				err = linkIn(r, ".", realHome, info.LocalLoginLinks)
			}
			r.Close()
		}
		sub.Close()
	}
	if err != nil {
		f.remove()
		return toolsFolder{}, err
	}
	return f, nil
}

// setUpAgentHome makes agent's home when it has none, points a turn of h at
// it (inAgentHome), and, where HOME moves there, copies the home_files in
// with nothing in a harness's config folder (harness.InConfig). It holds the
// agent's lock throughout, so two first turns of one agent at once never
// see each other's half-made home and never write its home_files record at
// once. A turn that starts while the person signs the home in with the
// tool's own line may fail; it is run again.
//
// On the tool's own login, which login the turn runs on is control's
// decision, homeLogin (run.Request.HomeLogin), applied here and never made
// again: the home's own, with every credential source pinned
// (harness.HomeLoginEnv), or the person's. A tool that reaches the person's
// login by a file gets it in a folder of the turn's own at loginAt
// (borrowsLogin), never through the agent's home. The one thing the runner
// refuses on its own is a turn control sent on the person's login while
// the home holds a login of its own, which control had not heard of yet
// (homeLoginUnheard).
func (e *Engine) setUpAgentHome(agent ids.AgentID, realHome string, h harness.Harness, env []string, ownLogin, homeLogin bool, homeFiles []string, loginAt toolsPlace) agentHomeSet {
	defer e.agentHomes.lock(agent)()
	dir, why := e.makeAgentHome(agent)
	if why != "" {
		return agentHomeSet{why: why}
	}
	i := h.Info()
	// No link to the person's login in a home that keeps one of its own,
	// on every turn (UnlinkPerson).
	if err := e.UnlinkPerson(agent, i); err != nil {
		return agentHomeSet{why: agentHomeLink}
	}
	homeLogin = homeLogin && ownLogin && i.HomeLogin != nil
	if ownLogin && !homeLogin && e.homes().HoldsOwnLogin(agent, i) {
		return agentHomeSet{loginWhy: homeLoginUnheard}
	}
	// Finding 4 (2026-12-22): a home that is the only login its tool can
	// use, with no login of its own yet (a new home), never starts the
	// tool: it would run signed out (agy prints a sign-in link and waits).
	// The tool's config folder is made, so the runner's probe reports the
	// home with its line (runner/homelogins.go), and control refuses the
	// next turn from that row.
	if homeLogin && !harness.LocalLoginInHome(i) && !e.homes().HoldsOwnLogin(agent, i) {
		if r, err := os.OpenRoot(dir); err == nil {
			r.MkdirAll(i.ConfigDir, 0o700)
			r.Close()
		}
		return agentHomeSet{signInWhy: NotSignedInHome(i, harness.HomeLoginLine(i, dir))}
	}
	out, moved, err := inAgentHome(dir, realHome, h, env, ownLogin && !homeLogin)
	if err != nil {
		return agentHomeSet{why: agentHomeLink}
	}
	var login toolsFolder
	switch {
	case homeLogin:
		out = harness.HomeLoginEnv(i, dir, out)
	case borrowsLogin(i, true, ownLogin, homeLogin):
		if login, err = newLoginFolder(loginAt, realHome, i); err != nil {
			return agentHomeSet{why: agentHomeLink}
		}
		out = setEnv(out, []string{i.ConfigEnv + "=" + filepath.Join(login.path(), i.ConfigDir)})
	}
	if moved {
		if err := homefiles.CopyGrantsOutside(dir, e.agentHomeRecord(agent), e.UserHome(), homeFiles, settings.SignInFiles(), harness.InConfig); err != nil {
			if login.name != "" {
				login.remove()
			}
			return agentHomeSet{grantsWhy: err.Error()}
		}
	}
	return agentHomeSet{dir: dir, env: out, moved: moved, homeLogin: homeLogin, login: login}
}

// NotSignedInHome is why a turn on its agent home's login did not start
// when the home holds no login of its own and its tool can use no other
// there: it ends with the line that signs it in.
func NotSignedInHome(info harness.Info, line string) string {
	return info.Label + " uses a login of this agent's own home on this machine, and it isn't signed in there, so the turn did not start." +
		" Sign it in, give this agent a key, or, to use your own login, create another agent with home person and start a new session with it. To sign it in, run this on this machine as you: " + line
}

// inAgentHome returns env with a turn of h pointed at home, its agent's own:
// h's ConfigEnv at its config folder there, or, for a harness with no
// ConfigEnv, HOME at home. With localLogin the turn gets the local login:
// the person's login at its default place under realHome, reached by h's
// LocalLoginEnv (and, when HOME moves, by its HomeLinks and the machine's
// links, machineHomeLinks). h's LocalLoginLinks are never made here: they go
// in a folder of the turn's own (borrowsLogin). A link goes only where no
// file of the home's own is: a login the agent was signed in to there is
// never replaced (linkFree). Without it, nothing of the person's login is
// reached: the turn runs on the home's own login, or on a key. movedHome
// says HOME is the agent's home. Every step in the home goes through an
// os.Root opened at it, so a link the agent left there never leads the
// runner out of it.
func inAgentHome(home, realHome string, h harness.Harness, env []string, localLogin bool) (out []string, movedHome bool, err error) {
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
	if localLogin {
		// Only a harness whose HOME moves to the agent's home and that keeps
		// no login of the home's own (harness.Info.HomeLogin nil) gets links
		// to the person's files in the home: in a home that may keep its
		// own, a link would let the probe read the person's login as the
		// home's, and a sign-in there write through it (agy, 2026-12-22).
		// Control sends no such turn (harness.LocalLoginInHome).
		// LocalLoginLinks never go there (borrowsLogin).
		var links []string
		if movedHome && i.HomeLogin == nil {
			links = append(slices.Clone(i.HomeLinks), machineHomeLinks...)
		}
		if len(links) > 0 {
			if !filepath.IsAbs(realHome) {
				return nil, movedHome, errors.New("run: no home to link from")
			}
			if err := linkFree(r, realHome, links); err != nil {
				return nil, movedHome, err
			}
		}
		set = append(set, i.LocalLoginEnv...)
	}
	return setEnv(out, set), movedHome, nil
}

// linkFree is linkIn at the root of r, but a name in the home that is there
// and is not a link is kept as it is: an agent signed in to its own home
// holds its login in a file there, which a turn on the
// local login must never remove (found 2026-12-21: linkIn's RemoveAll took
// codex's own auth.json).
func linkFree(r *os.Root, realHome string, links []string) error {
	var free []string
	for _, l := range links {
		if fi, err := r.Lstat(l); err == nil && fi.Mode()&fs.ModeSymlink == 0 {
			continue
		}
		free = append(free, l)
	}
	return linkIn(r, ".", realHome, free)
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
