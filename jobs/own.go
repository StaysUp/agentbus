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

import (
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/queue"
)

// ownLogin says j is a turn on its tool's own login: a turn on access
// subscription, of a harness whose registry entry offers it, while control
// runs plan turns that way (Config.OwnLogin). Asked only by start, whose
// answer is pinned on the attempt.
func (s *Server) ownLogin(j queue.Job) bool {
	if !s.cfg.OwnLogin || j.Kind != queue.KindTurn {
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
