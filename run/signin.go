package run

import (
	"strings"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
)

// SignedOutHome is the sentence a plan turn ends with when its agent's home
// holds a login of its own and its machine's probe reads it logged out, or
// its tool says that login ran out (signInRanOut). The turn never moves to
// the person's login; an agent with home person uses it. An
// agent's home never changes (agents.HomeFixed), and a session keeps its
// agent.
func SignedOutHome(info harness.Info, machine string) string {
	return event.Named(machine, UnnamedMachine, func(machine string) string {
		return info.Label + " is logged out for this agent on " + machine + ". " + signInHow
	})
}

// NotSignedInHome is the sentence a plan turn ends with when its agent's
// home holds no login of its own on machine: the runner's, at the turn's
// start (setUpAgentHome), and control's, from the home's row (jobs' loginOf).
func NotSignedInHome(info harness.Info, machine string) string {
	return event.Named(machine, UnnamedMachine, func(machine string) string {
		return info.Label + " isn't logged in for this agent on " + machine + ". " + signInHow
	})
}

// signInHow says how to log an agent's home in. The line itself is long, so it is
// named, not quoted: the agent's page in the cockpit and GET /api/v0/runners both
// have it, from the machine's probe of its homes (runner/homelogins.go). A minute,
// since control reads the login from the next probe, which the refused turn itself
// asks for (runner's probeNow).
const signInHow = "Copy the login line from the agent's page (GET /api/v0/runners has it too) and run it there, then send again in a minute. " +
	"Or give the agent a key, or use an agent that has your own login."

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

// signInRanOut is what a failed turn of info says when its error line
// holds the text its tool writes when its own sign-in ran out
// (harness.Info.SignInExpired), or "" when the vendor's line stands. Only
// the turn knows which login ran out and whether it could have saved a
// renewed one, so the sentence is picked here, not in harness/:
//   - on a login kept in its agent's own home (homeLogin): SignedOutHome;
//   - walled, on the machine's own login (the person's config, or an
//     agent's home made from 0.7.8 on): the box let the tool read that
//     login but never write it (on purpose), so it could not save a
//     renewed one. Running the tool once outside the box often renews it;
//   - any other turn (on a key): the vendor's line.
//
// No sentence says the login is good: that is not known. machine is the
// runner's name on control, "" when it does not know it.
func signInRanOut(info harness.Info, line, machine string, walled, ownLogin, homeLogin bool) string {
	if info.SignInExpired == "" || !strings.Contains(line, info.SignInExpired) || !ownLogin {
		return ""
	}
	if machine == "" {
		machine = UnnamedMachine
	}
	switch {
	case homeLogin:
		return SignedOutHome(info, machine)
	case walled:
		return event.Named(machine, UnnamedMachine, func(machine string) string {
			return info.Label + " could not renew its login from inside the box: a box never writes your own login. Run `" + info.Name +
				"` once in a terminal on " + machine + ", then send again."
		})
	default:
		command := info.LoginCommand
		if command == "" {
			command = info.Name
		}
		return event.Named(machine, UnnamedMachine, func(machine string) string {
			return info.Label + "'s login ran out on " + machine + ". Run `" + command + "` there, then send again."
		})
	}
}
