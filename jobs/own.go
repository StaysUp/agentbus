package jobs

// Who records a turn's model calls: the gateway that sends them to the
// vendor (0.6.11, design section 5.1). A turn on its tool's own login sends
// its calls from the runner's gateway to the vendor, on the tool's own login
// on the runner's machine, and the runner records every one of them, its
// agent's probes too, and sends them with the turn's record
// (runner/record.go); control holds no credential for it and gives it no
// stand-in. Any other turn's calls carry its stand-in to control's relay,
// which adds the key and records them (relay.go). So no call is recorded
// twice or not at all.
//
// Which of the two a turn is, is decided once, when its attempt starts
// (start, ownLogin below), and pinned on the attempt (queue.PinLogin,
// queue.Attempt.OwnLogin). Control's record route, the runner, and a
// runner's kept end after a restart all read it from there; nothing decides
// it again. The runner closes the vendor to the turn when its agent ends,
// before it settles the turn's calls (runner.CloseOwnLogin).
//
// Since 0.6.11 every plan turn is one (design section 6): there is no
// fallback to a token stored on control, and control reads none. A plan turn
// whose machine's row says its tool is not logged in, or whose tool's own
// login AgentBus cannot use (its entry marks subscription not usable), ends
// failed before its agent starts, with a sentence that says what to do
// (loginOf, notOwnLogin). Unknown lets it start: the tool's own error then
// says what happened (design 4.1, rule 4). This is the part of slice 2's
// start check slice 5 needs; the runner does not yet check its own probe.

import (
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/queue"
)

// ownLogin says j is a turn on its tool's own login: a turn on access
// subscription, of a harness whose registry entry offers it. Asked only by
// start, whose answer is pinned on the attempt.
func (s *Server) ownLogin(j queue.Job) bool {
	if j.Kind != queue.KindTurn {
		return false
	}
	sp, why := s.agentOf(j)
	if why != "" {
		return false
	}
	if sp.Access != "" && sp.Access != harness.Subscription {
		return false
	}
	h, ok := harness.Get(sp.Harness)
	return ok && harness.Offers(h.Info(), harness.Subscription)
}

// loginChoice is the whole of control's decision for j on rn, which start
// pins on the attempt once (queue.PinLogin): its tool's own login or a key
// (ownLogin), on its own login which one (loginOf), and why it cannot start
// now, on either (loginOf, signin).
func (s *Server) loginChoice(rn queue.Runner, j queue.Job) queue.LoginChoice {
	if !s.ownLogin(j) {
		return queue.LoginChoice{Refused: s.signin(j)}
	}
	home, why := s.loginOf(rn, j)
	return queue.LoginChoice{Own: true, Home: home, Refused: why}
}

// loginOf decides, once for an attempt (start pins it), which login j, a
// turn on its tool's own login, runs on rn: home, the login in its agent's
// own home, or else the one of rn's user; and why, if anything, it cannot
// run there now ("" otherwise). Control is the one owner of this decision:
// it reads rn's report by its own clock (queue.Runner.HomeLogin, ReadCLI),
// and the runner applies the answer and holds no reading of its own
// (run.Request.HomeLogin). For an agent whose home is its own, of a tool
// that keeps a login there (harness.Info.HomeLogin), from the home's row
// (his decisions 1 and P2, 2026-12-21):
//
//   - read yes: the home's login.
//   - the home holds a login of its own (row.Own), read no: refused, with a
//     sentence naming the tool's own line that signs it in again
//     (row.Line). It never moves to the person's login in silence.
//   - the home holds a login of its own, read unknown (not probed yet, or
//     the probe of homes gone stale): the home's login, since the person
//     signed it in there.
//   - a tool whose home holds nothing of the person's login
//     (harness.LocalLoginInHome false: agy, whose switch is HOME), read
//     no: refused, with a sentence naming row.Line; read unknown or not
//     probed yet: the home's login, so the runner makes the home and its
//     probe then reports the line.
//   - otherwise: the person's login, as for every other agent.
//
// On the person's login, rn's row for the tool by control's clock says
// whether it is logged in there; unknown lets it start, and the tool's own
// error then says what happened.
func (s *Server) loginOf(rn queue.Runner, j queue.Job) (home bool, why string) {
	sp, bad := s.agentOf(j)
	if bad != "" {
		return false, ""
	}
	h, ok := harness.Get(sp.Harness)
	if !ok {
		return false, ""
	}
	now := s.cfg.Queue.Now()
	agentHome := sp.AgentHome == queue.HomeAgent && h.Info().HomeLogin != nil
	line := ""
	if agentHome {
		if row, ok := rn.HomeLogin(sp.AgentID, sp.Harness, now); ok {
			line = row.Line
			switch {
			case row.Login == harness.LoginYes:
				return true, ""
			case row.Own && row.Login == harness.LoginNo:
				return false, SignedOutHome(h.Info(), rn.Name, row.Line)
			case row.Own:
				return true, ""
			case row.Login == harness.LoginNo && !harness.LocalLoginInHome(h.Info()):
				return false, NotSignedInHome(h.Info(), rn.Name, row.Line)
			}
		}
		if !harness.LocalLoginInHome(h.Info()) {
			return true, ""
		}
	}
	switch rn.ReadCLI(sp.Harness, now).Login {
	case harness.LoginNo:
		if agentHome {
			return false, NotLoggedInHome(h.Info(), rn.Name, line)
		}
		return false, NotLoggedIn(h.Info(), rn.Name)
	case harness.LoginIneligible:
		return false, NotEligible(h.Info(), rn.Name)
	}
	return false, ""
}

// NotEligible is the sentence a plan turn ends with when its machine's row
// says the tool's vendor refuses the account logged in there: it names the
// tool and the machine.
func NotEligible(info harness.Info, machine string) string {
	return info.Label + " is logged in on " + machine + " with an account it says is not eligible. Log in there with another account, or give this agent a key."
}

// NotLoggedIn is the sentence a plan turn ends with when its machine's row
// says the tool is not logged in there (design 4.4): it names the tool, the
// machine and the tool's own login command (harness.Info.LoginCommand).
func NotLoggedIn(info harness.Info, machine string) string {
	how := "Log in to " + info.Label + " there"
	if info.LoginCommand != "" {
		how = "Run `" + info.LoginCommand + "` there"
	}
	return info.Label + " isn't logged in on " + machine + ". " + how + ", or give this agent a key."
}

// NotLoggedInHome is NotLoggedIn for a turn of an agent whose home is its
// own: neither its home nor the machine is signed in. It ends with how to
// sign the agent in to its own home: the tool's own line, as the machine
// reported it (queue.HomeLogin.Line), last, so it copies whole.
func NotLoggedInHome(info harness.Info, machine, line string) string {
	return info.Label + " isn't logged in on " + machine + ", in this agent's own home or for you. Give this agent a key, or sign it in. " + signInHow(machine, line)
}

// NotSignedInHome is the sentence a plan turn ends with when its agent's
// home is the only login its tool can use there (harness.LocalLoginInHome
// false) and its machine's probe reads it not signed in. It ends with the
// line that signs it in.
func NotSignedInHome(info harness.Info, machine, line string) string {
	return info.Label + " uses a login of this agent's own home on " + machine + ", and it isn't signed in there. " +
		"Sign it in, give this agent a key, or, to use your own login, create another agent with home person and start a new session with it. " + signInHow(machine, line)
}

// SignedOutHome is the sentence a plan turn ends with when its agent's home
// holds a login of its own and its machine's probe reads it signed out. The
// turn never moves to the person's login in silence; an agent with home
// person uses it. An agent's home never changes (agents.HomeFixed), and a
// session keeps its agent. It ends with the line that signs it in again.
func SignedOutHome(info harness.Info, machine, line string) string {
	return info.Label + " is signed out in this agent's own home on " + machine +
		". Sign it in again, or, to use your own login there, create another agent with home person and start a new session with it. " + signInHow(machine, line)
}

// signInHow says how to sign an agent's home in on machine: the line, when
// the machine reported one, last.
func signInHow(machine, line string) string {
	if line == "" {
		return "To sign it in, run on " + machine + " the line GET /api/v0/runners shows for its home."
	}
	return "To sign it in, run this on " + machine + " as you: " + line
}

// NotOwnLogin is the sentence a plan turn ends with when its tool's own login
// cannot be used through AgentBus: its entry does not offer access
// subscription, or marks it not usable (harness.Offers).
func NotOwnLogin(info harness.Info) string {
	return info.Label + " can't use its own login through AgentBus yet. Give this agent a key."
}
