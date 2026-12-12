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
// (loginWhy, notOwnLogin). Unknown lets it start: the tool's own error then
// says what happened (design 4.1, rule 4). This is the part of slice 2's
// start check slice 5 needs; the runner does not yet check its own probe.

import (
	"time"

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

// loginWhy is why rn cannot run j, a turn on its tool's own login, now:
// rn's row for the tool says, by control's clock, that it is not logged in
// there, or that its vendor refuses that login (queue.Runner.ReadCLI). ""
// otherwise, unknown included.
func (s *Server) loginWhy(rn queue.Runner, j queue.Job) string {
	sp, why := s.agentOf(j)
	if why != "" {
		return ""
	}
	h, ok := harness.Get(sp.Harness)
	if !ok {
		return ""
	}
	switch rn.ReadCLI(sp.Harness, time.Now()).Login {
	case harness.LoginNo:
		return NotLoggedIn(h.Info(), rn.Name)
	case harness.LoginIneligible:
		return NotEligible(h.Info(), rn.Name)
	}
	return ""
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

// NotOwnLogin is the sentence a plan turn ends with when its tool's own login
// cannot be used through AgentBus: its entry does not offer access
// subscription, or marks it not usable (harness.Offers).
func NotOwnLogin(info harness.Info) string {
	return info.Label + " can't use its own login through AgentBus yet. Give this agent a key."
}
