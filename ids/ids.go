// Package ids keeps identifiers with different meanings from standing in
// for one another.
//
// A SessionID names a conversation: a label that groups turns. A WorkspaceID
// names where turns run: the copy, its checkpoints, its folder, Apply and
// Discard. They are different strings, and the compiler keeps them apart, so no
// function about a copy can be handed a session by accident. The one bridge is
// a resolver that reads the record -- store.WorkspaceOf, queue.workspaceID, or
// the API's workspaceOf -- which takes a SessionID and returns the WorkspaceID
// of the workspace the session runs in. A session migrated from before
// workspaces is its own workspace, and that identity is the only place a raw
// conversion between the two is written.
package ids

// WorkspaceID names a workspace: the copy its turns share, its checkpoints and
// its folder.
type WorkspaceID string

// SessionID names a session: a conversation that groups turns.
type SessionID string

// FolderName names one folder of a workspace: its place under the copy's top,
// and the group its files are listed under in a review. It is set once, when
// the workspace is made, and never computed again. It is not a path and not a
// folder's reference, and the compiler keeps it apart from both.
type FolderName string

// CallerID names the person or saved agent that supplied a turn's message.
// Its kind determines which namespace the value belongs to.
type CallerID string

// AgentID names a saved agent, rather than the harness it runs. It is never the agent's
// name: a name is used again, and may even read like another agent's id.
type AgentID string

// AgentText is what a request says for an agent: an id or a name, as the person typed it.
// It is read as the id it means once, at the way in (the API's agentOf), and nothing
// else is asked of it.
type AgentText string

// MachineID names a machine (con_ and 16 hex digits), by the id it makes and keeps
// itself. So it is what a machine says it is, and never proves whose it is.
type MachineID string

// AutomationID names an automation, the same one after another took its name.
type AutomationID string

// OwnerID names the owner whose authority and subscription an agent uses.
type OwnerID string

// TurnID names one message and its answer.
type TurnID string

// MessageID names one message into a thread: what a caller (the person, or
// an agent through ask_agent) wrote, or a result AgentBus delivered. Control
// makes it when the turn is asked for (m_ and 16 hex digits). A retry repeats
// its message and keeps its id. It is A2A's messageId, and an ask's message id
// is the id its answer replies to.
type MessageID string
