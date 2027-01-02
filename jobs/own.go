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
	"time"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/homefiles"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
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
// own home, when that home is its own, or else the one of rn's user; and
// why, if anything, it cannot run there now ("" otherwise). It reads rn's
// report by its own clock (queue.Runner.HomeLogin, ReadCLI).
//
// One rule for every harness: a turn of an agent whose home is its own runs
// on the home's login or not at all, never on the person's. A home that was
// logged in and whose row reads no is refused, saying where the tool's own
// login line is (the row's line). Any other turn goes to the runner, which
// starts the tool only when the home holds a login of its own (run's
// setUpAgentHome), else ends the turn saying the same. So a home the person
// logged in since the last probe, up to a minute ago, runs its first message.
//
// On the person's login, rn's row for the tool says whether it is logged in
// there; unknown lets it start, and the tool's own error then says what
// happened.
//
// A login a turn found ended (its row says so) is the runner's to refuse, on
// either: it looks at the login as the turn starts (run.Engine), so one the
// person made again since the last probe works at once.
func (s *Server) loginOf(rn queue.Runner, j queue.Job) (home bool, why string) {
	sp, bad := s.agentOf(j)
	if bad != "" {
		return false, ""
	}
	now := s.cfg.Queue.Now()
	home, why = LoginOn(rn, sp, now)
	ended := rn.ReadCLI(sp.Harness, now).Ended
	if home {
		row, _ := rn.HomeLogin(sp.AgentID, sp.Harness, now)
		ended = row.Ended
	}
	if ended {
		why = ""
	}
	return home, why
}

// LoginOn is loginOf's rule for a turn of sp on its tool's own login on rn, read
// at now: the one rule a turn's start and the answer to an edit of its agent's
// home (api's loginsMissing) both ask. A login a turn found ended is a no here.
func LoginOn(rn queue.Runner, sp queue.Spec, now time.Time) (home bool, why string) {
	h, ok := harness.Get(sp.Harness)
	if !ok {
		return false, ""
	}
	// An agent made from 0.7.8 on with login machine runs on the machine's
	// login, its config in its own home: as for the person's config, the
	// machine's row says whether the tool is logged in there.
	if sp.AgentHome == queue.HomeAgent && sp.AgentLogin != harness.AgentLoginMachine {
		row, _ := rn.HomeLogin(sp.AgentID, sp.Harness, now)
		if row.Login == harness.LoginNo && row.Own {
			return true, run.SignedOutHome(h.Info(), rn.Name)
		}
		return true, ""
	}
	switch rn.ReadCLI(sp.Harness, now).Login {
	case harness.LoginNo:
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
	return event.Named(machine, run.UnnamedMachine, func(machine string) string {
		return info.Label + " is logged in on " + machine + " with an account it says is not eligible. Log in there with another account, or give this agent a key."
	})
}

// NotLoggedIn is the sentence a plan turn ends with when its machine's row
// says the tool is not logged in there (design 4.4): it names the tool, the
// machine and the tool's own login command (harness.Info.LoginCommand).
func NotLoggedIn(info harness.Info, machine string) string {
	return event.Named(machine, run.UnnamedMachine, func(machine string) string {
		return info.Label + " isn't logged in on " + machine + ". " + run.LogInThere(info) + ", or give this agent a key."
	})
}

// inOwnHome says j is a turn of an agent whose home is its own.
func (s *Server) inOwnHome(j queue.Job) bool {
	sp, bad := s.agentOf(j)
	return bad == "" && sp.AgentHome == queue.HomeAgent
}

// OlderBuilds is the sentence a turn of an agent made from 0.7.8 on
// (queue.Spec.AgentLogin) ends with on a runner older than BuildsHomes,
// which reads neither its login nor its files and would run it as
// an agent saved before. Asked at every start, as OlderLends is.
func OlderBuilds(machine string) string {
	return event.Named(machine, run.UnnamedMachine, func(machine string) string {
		return "The AgentBus on " + machine + " is older than control's and cannot set up this agent's own home. Update AgentBus there, then send again."
	})
}

// BuildsHomes is the first runner protocol that builds the home of an
// agent made from 0.7.8 on (ProtocolVersion, 27).
const BuildsHomes = 27

// TellsRules is the first runner protocol that tells a turn the rules of the keys
// above its agent's (ProtocolVersion, 29).
const TellsRules = 29

// OlderRules is the sentence a turn under rules ends with on a runner older than
// TellsRules, which would run it and tell it none.
func OlderRules(machine string) string {
	return event.Named(machine, run.UnnamedMachine, func(machine string) string {
		return "The AgentBus on " + machine + " is older than control's and cannot tell this agent the rules of the keys above it. Update AgentBus there, then send again."
	})
}

// FetchesFiles is the first runner protocol that fetches its agent's files by their
// hash (ProtocolVersion, 29).
const FetchesFiles = 29

// OlderFiles is the sentence a turn of an agent that has files ends with on a
// runner older than FetchesFiles, which would run it without them.
func OlderFiles(machine string) string {
	return event.Named(machine, run.UnnamedMachine, func(machine string) string {
		return "The AgentBus on " + machine + " is older than control's and cannot fetch this agent's files. Update AgentBus there, then send again."
	})
}

// filesWhy is why a turn of agent may not start on machine, whose runner speaks
// protocol, for the files it has, or "".
func filesWhy(agent *TurnAgent, machine string, protocol int) string {
	if len(agent.Files) > 0 && protocol < FetchesFiles {
		return OlderFiles(machine)
	}
	return ""
}

// rulesWhy is why a turn of agent may not start on machine, whose runner speaks
// protocol, for the rules it is under, or "".
func rulesWhy(agent *TurnAgent, machine string, protocol int) string {
	if len(agent.Rules) > 0 && protocol < TellsRules {
		return OlderRules(machine)
	}
	return run.ToldTooMuch(RulesTold(agent.Rules), agent.Name, agent.Description)
}

// RulesTold are rules as a turn is told them.
func RulesTold(rules []queue.KeyRules) []run.Rules {
	var out []run.Rules
	for _, r := range rules {
		out = append(out, run.Rules{Key: r.Key, Text: r.Rules})
	}
	return out
}

// OlderLends is the sentence a turn of an agent whose home is its own ends
// with, on its tool's own login, on a runner that took it before control was
// updated and speaks an older protocol, whose runners lent the person's login
// to it (ProtocolVersion, 23).
func OlderLends(machine string) string {
	return event.Named(machine, run.UnnamedMachine, func(machine string) string {
		return "The AgentBus on " + machine + " is older than control's, and could run this agent on your own login in place of its own. Update AgentBus there, then send again."
	})
}

// NotOwnLogin is the sentence a plan turn ends with when its tool's own login
// cannot be used through AgentBus: its entry does not offer access
// subscription, or marks it not usable (harness.Offers).
func NotOwnLogin(info harness.Info) string {
	return info.Label + " can't use its own login through AgentBus yet. Give this agent a key."
}

// filesOf are the files a turn of sp on ag is given: ag's, when sp runs in a home
// of the agent's own that the runner builds from its fields (queue.Spec.AgentLogin),
// else none. The home is sp's, as the turn was asked; the files are ag's as it is
// now. An agent moved to home person keeps its files, and a turn asked before the
// move still runs in its own home with them; one asked in the person's home gets
// none whatever the agent holds, since that home is never written.
func filesOf(sp queue.Spec, ag agents.Agent) map[string]homefiles.File {
	if sp.AgentHome != queue.HomeAgent || sp.AgentLogin == "" {
		return nil
	}
	return ag.Files
}
