// Package agentrow is a saved agent as control's database keeps it: the
// shape the queue stores (queue/agents.go) and the saved agents (package
// agents) read. It uses nothing of the module, so both may use it.
package agentrow

import "encoding/json"

// The states of a row.
const (
	// Saved is an agent the person has.
	Saved = ""
	// BuiltIn is a harness a turn may name by itself, such as claude or the
	// shell. It is in no list of agents: it is here because every turn acts
	// with its agent's key.
	BuiltIn = "builtin"
	// Removed is an agent that was removed. Its key has ended.
	Removed = "removed"
)

// Row is one agent. Data is the agent as JSON, empty for a built-in one.
type Row struct {
	ID    string
	Data  json.RawMessage
	State string
	// Key is the id of the agent's own key. The database fills it: a write
	// never names one.
	Key string
}

// Change is who changes an agent, and what the record says of it.
type Change struct {
	// Ref is the key (key_...) or the turn (t_...) that asks; "" is the person
	// with none.
	Ref string
	// By is the same as the record's event.By in JSON.
	By json.RawMessage
	// Keys are the names of what changed: the agent's id, id.field, or
	// id.removed. Never a value.
	Keys []string
	// Package is the package a new agent was made from, as the record's
	// event.PackageRef in JSON.
	Package json.RawMessage
}
