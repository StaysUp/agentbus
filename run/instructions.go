package run

// What AgentBus itself tells every turn, as an instruction of its agent's own:
// Claude Code's --append-system-prompt-file and codex's
// developer_instructions, never inside the prompt. First the saved agent's
// name and role (agentText), then the turn's own facts (turnText). The words
// are fixed: no setting holds a text for every turn (0.7.4). What a person
// wants an agent to be told is the agent's role, or the folder's AGENTS.md.
//
// Keep the text the same across a session's turns: own replay and the
// vendor's prompt cache rely on it. A session's workspace, so its mode, never
// changes.

import (
	"strings"

	"github.com/staysup/agentbus/settings"
)

// agentText is what a turn is told of its saved agent: its name, and its
// description when it has one. The description is the agent's role, up to
// 16 KiB (agents.MaxDescription): it is told whole, its lines as written,
// only the space around it trimmed. The same words, in the same place, for
// every harness. "" for a turn with no saved agent.
func agentText(name, description string) string {
	if name == "" {
		return ""
	}
	text := `You are the AgentBus agent "` + name + `".`
	if d := strings.TrimSpace(description); d != "" {
		text += " What you are for: " + d
	}
	return text
}

// turnText is what a turn cannot learn elsewhere: the session it is in, its
// workspace's mode, so where its edits go (modeText), and how it reaches
// AgentBus. tools says the turn has the agentbus MCP tools. It names few
// facts and points to the tools' own descriptions and the guide
// (/docs/llms.txt) for the rest, so each fact has one owner.
func turnText(session, mode string, tools bool) string {
	how := noToolsText
	if tools {
		how = toolsText
	}
	return "You work through AgentBus, in session " + session + ". " + modeText(mode) + "\n" + how
}

// modeText is the mode of the workspace the turn runs in, and what it means
// for the turn's edits. It is the workspace's mode, not the agent's: a Direct
// agent asked from a Copy session runs in the asker's copy, and is told Copy.
// Whether the turn may apply is not said here; the guide and call_api say it.
func modeText(mode string) string {
	switch mode {
	case settings.ModeDirect:
		return "Your mode is Direct: you work in the person's folder itself, and your edits land there at once."
	case settings.ModeCopy:
		return "Your mode is Copy: you work in your own copy of the person's folder, and your edits reach it only when applied."
	case settings.ModeSandbox:
		return "Your mode is Sandbox: like Copy, you work in your own copy of the person's folder, and your edits reach it only when applied. The person's rules decide each command and tool."
	}
	return ""
}

// toolsText is told to a turn with the agentbus MCP tools. It names no tool,
// route or rule: each tool describes itself, and the guide holds the rest
// (run_command for long commands, stopping a turn, reading a diff, who may
// apply).
const toolsText = `AgentBus gives you tools to work with other agents and with AgentBus itself. Each tool says what it does; for everything else, read the guide (call_api GET /docs/llms.txt).
Work you hand to others comes back as a later turn: don't wait for it.`

// noToolsText is told to a turn without them: the person's rules refuse the
// tools (tool:*), or the harness takes no tool server. Such a turn cannot
// reach AgentBus at all: an agent reaches it through tools only.
const noToolsText = `This turn has no AgentBus tools, so it cannot reach AgentBus: it cannot ask other agents or read the record.`

// ToolServerInstructions is the tool server's own instructions (POST
// /api/v0/mcp, initialize), which a harness may show its model. It describes
// the tools only: the turn's mode, folder and apply are its context's to say
// (modeText), once.
const ToolServerInstructions = "AgentBus tools. Each tool says what it does; the guide to everything else is call_api GET /docs/llms.txt."
