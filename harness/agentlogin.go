package harness

// Which login a saved agent's turns use when its home is its own (the
// agent's login): the tool's login on the machine that runs the turn, a
// login kept in the agent's home, or none, for an agent on a key. Each is a
// set of pins on the turn's environment and on the tool's settings layer,
// built from the same entry data as a home's own login (HomeLogin).

import (
	"maps"
	"slices"
	"strings"
)

// The agent's login (agents.Agent.Login, queue.Spec.AgentLogin).
const (
	// AgentLoginMachine: on access subscription, the tool's own login on
	// the machine that runs the turn, read from a config folder of the
	// agent's own (Info.MachineLogin).
	AgentLoginMachine = "machine"
	// AgentLoginHome: on access subscription, a login kept in the agent's
	// own home (Info.HomeLogin), which the person logs in there.
	AgentLoginHome = "home"
	// AgentLoginNone: on a key; the turn uses no login of the tool's.
	AgentLoginNone = "none"
)

// AgentLoginOf is the login an agent of info's harness on access uses
// from a home of its own: none on a key, machine for a tool that can read
// the machine's login from another config folder (Info.MachineLogin), else
// home.
func AgentLoginOf(info Info, access string) string {
	switch {
	case access != "" && access != Subscription:
		return AgentLoginNone
	case info.MachineLogin != nil:
		return AgentLoginMachine
	}
	return AgentLoginHome
}

// ValidAgentLogin says l names one of the agent's logins.
func ValidAgentLogin(l string) bool {
	return l == AgentLoginMachine || l == AgentLoginHome || l == AgentLoginNone
}

// machineLoginPins are the pins of a command of info on the machine's
// login from the agent home home: the switch at the home, every Clear
// variable at nothing, and each MachineLogin variable at its value. ok is
// false for a harness that cannot (no MachineLogin or no HomeLogin).
func machineLoginPins(info Info, home string) (pins map[string]string, ok bool) {
	if info.MachineLogin == nil || info.HomeLogin == nil {
		return nil, false
	}
	name, value, ok := HomeSwitch(info, home)
	if !ok {
		return nil, false
	}
	pins = map[string]string{name: value}
	for _, k := range info.HomeLogin.Clear {
		pins[k] = ""
	}
	maps.Copy(pins, info.MachineLogin)
	return pins, true
}

// MachineLoginEnv is env for a turn of info on the machine's login, its
// config in the agent home home: the switch set, every Clear variable
// removed, and each MachineLogin variable set to its value, an empty one
// too (claude's store variable, empty, is the machine's default login).
// ok is false for a harness that cannot run so.
func MachineLoginEnv(info Info, home string, env []string) (out []string, ok bool) {
	pins, ok := machineLoginPins(info, home)
	if !ok {
		return nil, false
	}
	var set []string
	for _, k := range slices.Sorted(maps.Keys(pins)) {
		if _, machine := info.MachineLogin[k]; pins[k] != "" || machine {
			set = append(set, k+"="+pins[k])
		}
	}
	return withEnv(slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return slices.Contains(info.HomeLogin.Clear, k)
	}), set), true
}

// MachineLoginCommand is the argv after the program of a turn of info on
// the machine's login, before args: the entry's Pin, then every Clear
// variable at nothing in the tool's settings layer (HomeLogin.Settings).
// The MachineLogin variables stay out of that layer: claude reads an empty
// value there as unset, which would look for the login in the agent's
// home. Nil for a harness that cannot run so.
func MachineLoginCommand(info Info, home string, args []string) []string {
	if _, ok := machineLoginPins(info, home); !ok {
		return slices.Clone(args)
	}
	out := slices.Clone(info.HomeLogin.Pin)
	if info.HomeLogin.Settings != nil {
		pins := map[string]string{}
		for _, k := range info.HomeLogin.Clear {
			pins[k] = ""
		}
		out = append(out, info.HomeLogin.Settings(pins)...)
	}
	return append(out, args...)
}

// keyHomePins are HomeLoginPins for a turn of info on a key in the agent
// home home, but for the variables the key's wire sets itself (wire, by
// name): every store the tool could find a login in points into the home,
// and every other credential variable is cleared, so the turn reaches no
// login of the machine's.
func keyHomePins(info Info, home string, wire []string) map[string]string {
	pins := HomeLoginPins(info, home)
	for _, kv := range wire {
		k, _, _ := strings.Cut(kv, "=")
		delete(pins, k)
	}
	return pins
}

// KeyHomeEnv is env for a turn of info on a key in the agent home home:
// each pin of keyHomePins in place of what env held, a pin at nothing
// removed. The variables the wire sets (wire, NAME=value or NAME=) are left
// as env has them. Env unchanged for a harness with no HomeLogin.
func KeyHomeEnv(info Info, home string, env, wire []string) []string {
	pins := keyHomePins(info, home, wire)
	if pins == nil {
		return slices.Clone(env)
	}
	var set []string
	for _, k := range slices.Sorted(maps.Keys(pins)) {
		if pins[k] != "" {
			set = append(set, k+"="+pins[k])
		}
	}
	return withEnv(slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		v, pinned := pins[k]
		return pinned && v == ""
	}), set)
}

// KeyHomeCommand is the argv after the program of a turn of info on a key
// in the agent home home, to go before the wire's own arguments: the
// entry's Pin, then keyHomePins in the tool's settings layer. The wire's
// --settings comes after, so a value it sets is kept when the two are
// folded into one (CombineSettings). Empty for a harness with no
// HomeLogin.
func KeyHomeCommand(info Info, home string, wire []string) []string {
	pins := keyHomePins(info, home, wire)
	if pins == nil {
		return nil
	}
	out := slices.Clone(info.HomeLogin.Pin)
	if info.HomeLogin.Settings != nil {
		out = append(out, info.HomeLogin.Settings(pins)...)
	}
	return out
}
