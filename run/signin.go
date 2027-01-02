package run

import (
	"net/http"
	"slices"
	"strings"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
)

// SignedOutHome is the sentence a plan turn ends with when its agent's home
// holds a login of its own and its machine's probe reads it logged out. One
// whose login stops working while it runs says so by loginEnded. The turn
// never moves to the person's login; an agent with home person uses it. A
// turn's home is its spec's, fixed when it was asked (queue.Spec.AgentHome),
// so an edit of the agent's home reaches only the turns asked after it.
func SignedOutHome(info harness.Info, machine string) string {
	return event.Named(machine, UnnamedMachine, func(machine string) string {
		return info.Label + " is logged out for this agent on " + machine + ". " + signInHow
	})
}

// NotSignedInHome is the sentence a plan turn ends with when its agent's
// home holds no login of its own on machine: the runner's, at the turn's
// start (setUpAgentHome).
func NotSignedInHome(info harness.Info, machine string) string {
	return event.Named(machine, UnnamedMachine, func(machine string) string {
		return info.Label + " isn't logged in for this agent on " + machine + ". " + signInHow
	})
}

// signInHow says how to log an agent's home in. The line itself is long, so it is
// named, not quoted: the agent's page in the cockpit has it, under Logins, from
// the machine's probe of its homes (runner/homelogins.go). A person reads this, so
// it names no API address: listRunners' description says where a caller finds the
// line. A minute, since control reads the login from the next probe, which the
// refused turn itself asks for (runner's probeNow).
const signInHow = copyLoginLine + " Or give the agent a key, or use an agent that has your own login."

// copyLoginLine is the first half of signInHow: the cure alone.
const copyLoginLine = "Copy the login line from the agent's page in the cockpit, under Logins, and run it there, then send again in a minute."

// UnnamedMachine names the machine in a sentence when the runner does not know its
// own name on control (runnerName), or when the name would make it too long
// (event.Named).
const UnnamedMachine = "the machine that runs it"

// runnerName is the runner's name on control (Config.RunnerName), "" when it
// does not know it.
func (e *Engine) runnerName() string {
	if e.cfg.RunnerName == nil {
		return ""
	}
	return e.cfg.RunnerName()
}

// credential is what a turn's agent reached its model with: its tool's own
// login, kept in its agent's home or the machine's, or a key.
type credential struct {
	ownLogin  bool   // the tool's own login (Request.OwnLogin)
	homeLogin bool   // with ownLogin: the one in its agent's own home
	loginEnv  string // with ownLogin: the variable of the runner's own environment that gives it (harness.Info.LoginEnv), "" for a stored one
	access    string // with no ownLogin: the kind of key (harness.Access.Kind)
}

// loginEnded is what a failed turn of info says when the login or key its
// agent used no longer works, or "" when it failed of something else. First one
// short sentence of ours: the tool, the machine, and how to put it right. Then
// what the tool said, as it said it, cut to the error's one line; the caller
// keeps all of it in the tail.
//
// It is known by a fact first: the vendor answered the turn's last call with
// 401 (status and why, store.LastAnswer). Else by the text the tool was seen to
// write (harness.Info.SignInExpired) in line, its own error line, "" when it
// wrote none. A plan limit (429), a refusal (403) and a vendor out of reach
// have another status, so they stand as they are. So does a 401 that names an
// API key on the tool's own login: the person logged the tool in with a key,
// and that key is wrong, which is no login that ran out.
//
// The sentence never says why the login stopped working (it ran out, or was
// ended elsewhere): the vendor's words after it do. machine is the runner's
// name on control, "" when it does not know it.
func loginEnded(info harness.Info, line string, status int, why, machine string, on credential) string {
	said := func(s string) bool { return strings.Contains(line, s) }
	if status != http.StatusUnauthorized && !slices.ContainsFunc(info.SignInExpired, said) {
		return ""
	}
	if machine == "" {
		machine = UnnamedMachine
	}
	var ours string
	switch {
	case on.ownLogin && (namesKey(line) || namesKey(why)):
		return ""
	case on.ownLogin:
		ours = noLongerWorks(info, machine, on)
	default:
		i := slices.IndexFunc(info.Access, func(a harness.Access) bool { return a.Kind == on.access })
		if i < 0 || on.access == harness.Subscription {
			return ""
		}
		key := info.Access[i].Label
		ours = event.Named(machine, UnnamedMachine, func(machine string) string {
			return "The " + key + " " + info.Label + " used on " + machine +
				" was refused. Set it again on the Models page in the cockpit, then send again."
		})
	}
	if line != "" {
		return event.ErrorLine(ours + " " + info.Label + " said: " + line)
	}
	if why = event.ErrorLine(why); why != "" {
		return event.ErrorLine(ours + " The vendor said: " + why)
	}
	return ours
}

// noLongerWorks is the sentence for a login of info that ended, in its agent's
// home or the machine's, and what puts it right: loginEnded's own, and the whole
// of what a turn says that does not start on such a login (launch). The tool's
// login command changes only a stored login, never one the runner's environment
// gives, which the tool reads first.
func noLongerWorks(info harness.Info, machine string, on credential) string {
	if machine == "" {
		machine = UnnamedMachine
	}
	return event.Named(machine, UnnamedMachine, func(machine string) string {
		if on.homeLogin {
			return info.Label + "'s login for this agent on " + machine + " no longer works. " + copyLoginLine
		}
		if on.loginEnv != "" {
			return info.Label + "'s login on " + machine + " no longer works. The runner there takes it from " + on.loginEnv +
				": set a new one, start the runner again, then send again."
		}
		return info.Label + "'s login on " + machine + " no longer works. " + LogInThere(info) + ", then send again."
	})
}

// namesKey says s, a vendor's or a tool's error, is about an API key.
func namesKey(s string) bool {
	return strings.Contains(strings.NewReplacer("-", " ", "_", " ").Replace(strings.ToLower(s)), "api key")
}

// LogInThere says how to log info's tool in on a machine a sentence has just
// named: the tool's own command (harness.Info.LoginCommand).
func LogInThere(info harness.Info) string {
	if info.LoginCommand == "" {
		return "Log in to " + info.Label + " there"
	}
	return "Run `" + info.LoginCommand + "` there"
}
