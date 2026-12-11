package settings

// The instructions are the text every turn gets as an instruction of its
// agent's own: Claude Code's --append-system-prompt and codex's
// developer_instructions, never inside the prompt. The store keeps them.
// {session} in them becomes the turn's session id, {mode} the mode of the
// workspace the turn runs in (ModeText), and {tools} how the turn reaches
// AgentBus: ToolsText when it has the agentbus MCP tools, else NoToolsText
// (package run). They name few facts and point to the tools' own
// descriptions and the guide (/docs/llms.txt) for the rest, so each fact has
// one owner. Keep the text the same across a session's turns: own replay and
// the vendor's prompt cache rely on it. A session's workspace, so its mode,
// never changes.

import (
	"errors"
	"slices"
	"strings"
	"unicode/utf8"
)

// MaxInstructions bounds the text, in bytes: it goes on the agent's command
// line.
const MaxInstructions = 64 << 10

// DefaultInstructions is the text of a missing file, and what the file store
// writes when the file is missing. An empty file gives no instructions.
const DefaultInstructions = `You work through AgentBus, in session {session}. {mode}
{tools}
`

// pastDefaults are the texts DefaultInstructions held before, newest first.
// A store holding one of them holds the default (IsDefaultInstructions): an
// older release wrote it, not the person, and its words are no longer true.
// Until 2026-12-10 every turn was told it worked in a copy, a Direct one too.
var pastDefaults = []string{
	`You work through AgentBus, in session {session}. A turn is one message to you, your reply and your changes.
Your folder is usually your session's own copy of the person's folder. Your edits stay in the copy. They reach the person's folder only when a turn is applied.
{tools}
`,
	`You work through AgentBus, in session {session}. A turn is one message to you, your reply and your changes.
Your folder is usually your session's own copy of the person's folder. Your edits stay in the copy. They reach the person's folder only when a turn is applied.
Call AgentBus with agentbus-api METHOD PATH [JSON]. Replace T with a turn id.
- List this session's turns, with each id, number, state and cost: agentbus-api GET /api/v0/turns
- Apply a turn to the person's folder (its changes and the earlier turns' that are not applied yet): agentbus-api POST /api/v0/turns/T/apply
- Ask another agent to review a turn: agentbus-api POST /api/v0/turns/T/review '{"agent":"<agent id>"}'. Pick an agent other than the one that did the turn. List the agents: agentbus-api GET /api/v0/agents. These are AgentBus agents, not your harness's own agents or subagents.
- Read a turn, its state, cost and a review's verdict: agentbus-api GET /api/v0/turns/T
- Stop a turn: agentbus-api POST /api/v0/turns/T/stop
- Search this session's history: agentbus-api GET "/api/v0/sessions/{session}/search?q=<text>", with <text> URL-encoded.
Work you ask for comes back to you as a later turn: do not wait for it. More: agentbus-api GET /docs/llms.txt
`,
	`Your session's earlier turns are stored by AgentBus. To look something up, run:
agentbus-api GET "/api/v0/sessions/{session}/search?q=<text>"
with <text> URL-encoded. Each hit's "read" is a path you can GET the same way, for the whole of what matched.
You can also ask other agents with the same command: start a turn on any saved agent, continue one, or ask for a review. Do not wait for them: each result comes back to you as a later turn. How: agentbus-api GET /docs/llms.txt, section "Ask other agents".
AgentBus agents are not your harness's own agents or subagents. To list them: agentbus-api GET /api/v0/agents
`,
	`Your session's earlier turns are stored by AgentBus. To look something up, run:
agentbus-api GET "/api/v0/sessions/{session}/search?q=<text>"
with <text> URL-encoded. Each hit's "read" is a path you can GET the same way, for the whole of what matched.
You can also ask other agents with the same command: start a turn on any saved agent, continue one, or ask for a review. Do not wait for them: each result comes back to you as a later turn. How: agentbus-api GET /docs/llms.txt, section "Ask other agents".
`,
}

// IsDefaultInstructions says text is the default: today's, or one an older
// release wrote. A person's own text is never the default, so it is kept.
func IsDefaultInstructions(text string) bool {
	return text == DefaultInstructions || slices.Contains(pastDefaults, text)
}

// instructionsReadAs is the text a store holding text reads as: a past
// default is today's. It is the one owner of that fact, so the version a read
// returns and the version a save returns and checks are of the same text.
func instructionsReadAs(text string) string {
	if IsDefaultInstructions(text) {
		return DefaultInstructions
	}
	return text
}

// ModeText is what {mode} becomes: the mode of the workspace the turn runs
// in, and what it means for the turn's edits. It is the workspace's mode, not
// the agent's: a Direct agent asked from a Copy session runs in the asker's
// copy, and is told Copy. Whether the turn may apply is not said here; the
// guide and call_api say it.
func ModeText(mode string) string {
	switch mode {
	case ModeDirect:
		return "Your mode is Direct: you work in the person's folder itself, and your edits land there at once."
	case ModeCopy:
		return "Your mode is Copy: you work in your own copy of the person's folder, and your edits reach it only when applied."
	case ModeSandbox:
		return "Your mode is Sandbox: like Copy, you work in your own copy of the person's folder, and your edits reach it only when applied. The person's rules decide each command and tool."
	}
	return ""
}

// ToolsText is what {tools} becomes for a turn with the agentbus MCP tools.
// It names no tool, route or rule: each tool describes itself, and the guide
// holds the rest (run_command for long commands, stopping a turn, reading a
// diff, who may apply).
func ToolsText() string {
	return `AgentBus gives you tools to work with other agents and with AgentBus itself. Each tool says what it does; for everything else, read the guide (call_api GET /docs/llms.txt).
Work you hand to others comes back as a later turn: don't wait for it.`
}

// NoToolsText is what {tools} becomes for a turn without them: the person's
// rules refuse the tools (tool:*), or the harness takes no tool server. Such a
// turn cannot reach AgentBus at all: an agent reaches it through tools only.
func NoToolsText() string {
	return `This turn has no AgentBus tools, so it cannot reach AgentBus: it cannot ask other agents or read the record.`
}

// ToolServerInstructions is the tool server's own instructions (POST
// /api/v0/mcp, initialize), which a harness may show its model. It describes
// the tools only: the turn's mode, folder and apply are its context's to say
// (ModeText), once.
func ToolServerInstructions() string {
	return "AgentBus tools. Each tool says what it does; the guide to everything else is call_api GET /docs/llms.txt."
}

// CheckInstructions refuses text a turn cannot carry.
func CheckInstructions(b []byte) error {
	switch {
	case len(b) > MaxInstructions:
		return errors.New("it is over 64 KiB")
	case !utf8.Valid(b):
		return errors.New("it is not UTF-8 text")
	case strings.ContainsRune(string(b), 0):
		return errors.New("it holds a NUL byte")
	}
	return nil
}
