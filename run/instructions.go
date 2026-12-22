package run

// The instructions every turn gets come from the settings store
// (settings.Store), read at the start of every turn. {session} in them
// becomes the turn's session id, {mode} its workspace's mode, and {tools} how
// the turn reaches AgentBus.

import (
	"strings"

	"github.com/staysup/agentbus/settings"
)

// instructions is the text for a turn of session: the store's, or the
// default when there is no store, with {session} filled in and trailing space
// cut. {mode} and {tools} are left for withTurn. "" when the text holds
// nothing else.
func (e *Engine) instructions(session string) (string, error) {
	text := settings.DefaultInstructions
	if e.cfg.Settings != nil {
		var err error
		if text, _, err = e.cfg.Settings.Instructions(); err != nil {
			return "", err
		}
	}
	return e.fillInstructions(text, session), nil
}

// fillInstructions is text, the store's instructions, for a turn of
// session: {session} filled in and trailing space cut.
func (e *Engine) fillInstructions(text, session string) string {
	return strings.TrimRight(strings.ReplaceAll(text, "{session}", session), " \t\r\n")
}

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

// withTurn fills {mode} and {tools} in text, a turn's instructions: mode is
// the mode of the workspace the turn runs in (settings.ModeText), and tools
// says the turn has the agentbus MCP tools (settings.ToolsText), else it
// cannot reach AgentBus (settings.NoToolsText). Both are fixed for a session,
// so every turn of it gets the same text.
func withTurn(text, mode string, tools bool) string {
	how := settings.NoToolsText()
	if tools {
		how = settings.ToolsText()
	}
	text = strings.ReplaceAll(text, "{mode}", settings.ModeText(mode))
	return strings.ReplaceAll(text, "{tools}", how)
}
