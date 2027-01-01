package run

// A login that has ended (#989). A tool's status command says that it holds a
// login, and does not ask its vendor whether that login still works: codex-cli
// 0.180.0 said "Logged in using ChatGPT", exit 0, of a made-up login whose every
// turn failed with "Your access token could not be refreshed" (2026-12-31,
// macOS). So a turn that failed because its login ended (loginEnded) leaves a
// mark here, and until that login changes or works again the runner reports it
// ended (runner's report) and starts no tool on it (launch).
//
// The mark is of one login: the machine's of a tool, or one agent home's own. It
// says how the login stood as the failing turn started, never what it holds:
// when the tool's login file last changed, or that the login came from this
// runner's own environment (loginStamp). A login that stands otherwise now is
// another one, so nobody has to remove the mark, and a person who logged in
// again while the turn still ran is not asked twice.
//
// Claude Code needs no mark once the renewal of its login was refused: 2.1.358 then
// takes the login out of its Keychain item itself, and claude auth status, which a
// failed turn makes the runner ask at once, says loggedIn false (2026-12-31, macOS
// 26.7.1, a made-up login). So a login in the Keychain is left to what its tool says.

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
)

// loginsRecord is the folder in Config.HomesMade that holds the mark of each
// tool's login on the machine, <harness>.ended. An agent home's own is beside
// the home's record, <agent id>.<harness>.ended, and goes with it
// (RemoveAgentHome). No session's record is ever named so, as with
// agentHomesRecord.
const loginsRecord = "logins"

// heldLogin is one login as it stands: where its mark is kept, and its stamp,
// "" for one whose change the runner could not tell, which is never marked.
type heldLogin struct{ mark, stamp string }

// heldLogin is info's login now: the one in agent's own home, or, with no
// agent, the machine's, which env, the runner's own environment, finds.
func (e *Engine) heldLogin(info harness.Info, agent ids.AgentID, env []string) heldLogin {
	if info.HomeLogin == nil || e.cfg.HomesMade == "" {
		return heldLogin{}
	}
	if agent == "" {
		return heldLogin{mark: filepath.Join(e.cfg.HomesMade, loginsRecord, info.Name+".ended"),
			stamp: e.loginStamp(info, runtime.GOOS, configDir(info, env, ""), env, false)}
	}
	home, ok, _ := e.homes().Own(agent)
	if !ok {
		return heldLogin{}
	}
	return heldLogin{mark: e.homes().Record(agent) + "." + info.Name + ".ended",
		stamp: e.loginStamp(info, runtime.GOOS, filepath.Join(home, info.ConfigDir), nil, true)}
}

// loginStamp is what changes when the login of info in its config folder dir
// does, "" when nothing the runner may look at says so. It reads no login: of
// the tool's login file, only its time and size.
//
// A login in the runner's own environment (Info.LoginEnv) is used ahead of any
// stored one, and changes only when the runner starts again. Another variable
// there that picks a credential (HomeLogin.Clear), or names another place for a
// stored one (HomeLogin.Stores), makes the login here one the tool may not use,
// so no file of it says anything. Neither does a file for a tool that keeps its
// login in the system's own store (Info.InKeychain): claude's on macOS, agy's on
// any, for a keyring may hold it on Linux. In an agent's home agy finds no such
// store, and keeps a file.
//
// The person's own settings file may hold a login that goes ahead of either
// (HomeLogin.SettingsFile), so its time and size are in the stamp too. In an agent's
// home no login there is used.
func (e *Engine) loginStamp(info harness.Info, goos, dir string, env []string, inHome bool) string {
	settings := ""
	if f := info.HomeLogin.SettingsFile; f != "" && !inHome && filepath.IsAbs(dir) {
		if fi, err := os.Stat(filepath.Join(dir, f)); err == nil {
			settings = fmt.Sprintf(" settings %d %d", fi.ModTime().UnixNano(), fi.Size())
		}
	}
	if info.LoginEnv != "" && envValue(env, info.LoginEnv) != "" {
		return "environment " + e.began + settings
	}
	for _, k := range info.HomeLogin.Clear {
		if envValue(env, k) != "" {
			return ""
		}
	}
	for k := range info.HomeLogin.Stores {
		if envValue(env, k) != "" {
			return ""
		}
	}
	if byHome := info.ConfigEnv == ""; info.InKeychain && (byHome && !inHome || !byHome && goos == "darwin") {
		return ""
	}
	if !filepath.IsAbs(dir) {
		return ""
	}
	for _, f := range info.HomeLogin.Files {
		fi, err := os.Stat(filepath.Join(dir, strings.TrimPrefix(f, info.ConfigDir+"/")))
		if err == nil && fi.Mode().IsRegular() {
			return fmt.Sprintf("file %d %d", fi.ModTime().UnixNano(), fi.Size()) + settings
		}
	}
	return ""
}

// ended says a turn found l ended, and it stands as it did then.
func (l heldLogin) ended() bool {
	if l.stamp == "" {
		return false
	}
	b, err := os.ReadFile(l.mark)
	return err == nil && string(b) == l.stamp
}

// LoginEnded says info's login, agent's own or, with no agent, the machine's by
// the runner's environment env, is one a turn here found ended. The runner's
// report asks it, whatever the tool's status command says.
func (e *Engine) LoginEnded(info harness.Info, agent ids.AgentID, env []string) bool {
	return e.heldLogin(info, agent, env).ended()
}

// loginWords is the vendors' last word on each login this engine's turns ran on,
// by its mark. Turns on one login run side by side and end in any order, so what
// was answered last counts, not which turn ended last.
type loginWords struct {
	mu sync.Mutex
	of map[string]loginWord
}

// loginWord is one login as it stood (stamp), and where in the record the last
// answer is that took it, and the last that refused it.
type loginWord struct {
	stamp         string
	took, refused int64
}

// noteLogin keeps what a turn that ran on l found of it: a login refused last is
// marked, and one taken last loses the mark of an earlier turn, or of one that ran
// beside this one. holds answers the turn's login as it stands now: once the person
// has logged in again, the turn's failure says nothing of the login that is there. left
// is the record's end as the turn's tool exited, before the turn was settled.
//
// An answer is written down once its reply is over, so of two calls a turn made at
// once it is not known which the vendor answered first. One taken that is written
// down after the refusal leaves no mark: a login that did end costs one more turn,
// and one that works, refused, would cost every turn until the person logs in.
func (e *Engine) noteLogin(l heldLogin, holds func() heldLogin, session, turn, harnessName string, ended bool, left int64) {
	if l.stamp == "" {
		return
	}
	var at int64
	if ended {
		status, _, seq, err := e.cfg.Store.LastAnswer(session, turn)
		if at = seq; err != nil || status != http.StatusUnauthorized {
			at = left // only the tool said so
		} else if took, err := e.cfg.Store.LastTaken(session, turn); err == nil && took > at {
			ended, at = false, took
		}
	} else {
		// Whatever came of the turn's calls after it: none of that is the login's.
		seq, err := e.cfg.Store.LastTaken(session, turn)
		if at = seq; err != nil || at == 0 {
			return
		}
	}
	// Held until the mark is written: between the two, a turn with a later answer
	// would find no mark to remove, and a login that works would stay refused.
	e.loginWords.mu.Lock()
	defer e.loginWords.mu.Unlock()
	if now := holds(); now.stamp != l.stamp {
		if ended || now.stamp == "" {
			return
		}
		// Its tool renewed it, or the person logged in again: which is not known.
		// What the vendor took counts for the login that is there, so that one
		// that works is not refused.
		l = now
	}
	word := e.loginWords.of[l.mark]
	if word.stamp != l.stamp {
		word = loginWord{stamp: l.stamp}
	}
	if ended {
		word.refused = max(word.refused, at)
	} else {
		word.took = max(word.took, at)
	}
	if e.loginWords.of == nil {
		e.loginWords.of = map[string]loginWord{}
	}
	e.loginWords.of[l.mark] = word

	log := func(what string) { e.cfg.Logf("%s session=%s turn=%s harness=%s", what, session, turn, harnessName) }
	switch marked := l.ended(); {
	case word.refused > word.took && !marked:
		err := os.MkdirAll(filepath.Dir(l.mark), 0o700)
		if err == nil {
			err = os.WriteFile(l.mark, []byte(l.stamp), 0o600)
		}
		if err != nil {
			log("run.login_mark_unwritten")
			return
		}
		log("run.login_ended")
	case word.took >= word.refused && marked: // at the same place, which came first is not known
		if os.Remove(l.mark) == nil {
			log("run.login_works")
		}
	}
}
