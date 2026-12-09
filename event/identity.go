package event

import "github.com/staysup/agentbus/ids"

// CallerKind distinguishes a person's message from a message by an agent.
type CallerKind string

const (
	CallerPerson CallerKind = "person"
	CallerAgent  CallerKind = "agent"
)

// Caller identifies the author of a turn's message. An agent caller also
// names the turn that asked, so two asks by the same agent stay distinct.
type Caller struct {
	Kind CallerKind   `json:"kind" enum:"person,agent" doc:"person: the record's owner supplied the message. agent: another agent's turn supplied it."`
	ID   ids.CallerID `json:"id,omitempty" doc:"For person, the owner's id. For agent, the saved agent's id; absent if the caller ran by harness name alone or its earlier record is unavailable."`
	Turn ids.TurnID   `json:"turn,omitempty" doc:"For agent, the turn that supplied the message. Absent for person."`
	// KeyID and KeyName, for person: the API key the person supplied the
	// message with, from control's table (0.6.15).
	KeyID   string `json:"key_id,omitempty" doc:"For person, the id of the API key the message came with. Absent for agent, and before 0.6.15."`
	KeyName string `json:"key_name,omitempty" doc:"For person, the name of the API key the message came with: the person, through that key. Never its value. Absent for agent, and before 0.6.15."`
}

// OwnerKind leaves room for an owner other than a person without changing
// the identity's shape. Only person is written today.
type OwnerKind string

const OwnerPerson OwnerKind = "person"

// Owner identifies whose authority and subscription an agent uses.
type Owner struct {
	Kind OwnerKind   `json:"kind" doc:"The owner's kind. Today person; the shape also permits a team owner later."`
	ID   ids.OwnerID `json:"id" doc:"The record owner's stable id (own_ and 16 hex digits)."`
}
