package credentials

// Control's subscriptions folder: the key files kept there before 0.7.1
// (keys.go), and the token files a Connect kept there before 0.6.11.
//
// Since 0.6.11 a plan turn uses its tool's own login on the machine that runs
// it, and control holds no personal login. Since 0.7.1 a model key is a
// secret of control's store (secrets.go). No file of this folder is opened
// again: not for a turn, not to renew it, not to list models. Nothing lists
// one, and nothing removes one (keep data, decided 2026-12-14): each stays on
// disk as it is.

import "github.com/staysup/agentbus/redact"

// Subscriptions is the folder that holds them.
type Subscriptions struct {
	Dir string
}

// known is the one way a key the store keeps becomes a known value of this
// process, never forgotten (redact.Known): every key it writes or reads, so
// whatever uses one has it known first.
func known(vals ...string) { redact.Known.Pin(vals...) }
