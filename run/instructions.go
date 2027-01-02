package run

// What AgentBus itself tells every turn, as an instruction of its agent's own:
// Claude Code's --append-system-prompt-file and codex's
// developer_instructions. First the rules of the keys
// above its agent's (rulesText), then the saved agent's name and role
// (agentText), then what its memory files are (memoryText), then the turn's own
// facts (turnText). The words are
// fixed: no setting holds a text for every turn (0.7.4). What a person wants an
// agent to be told is the agent's role, the rules of a key above it, or the
// folder's AGENTS.md.
//
// The rules and the role reach every turn of a model. Where the tool has no such
// flag, the person's own config holds its place, or the text does not fit in it, they
// go at the head of the turn's own message (toldFirst), and the rest is left out.
//
// A tool whose own resume keeps the instructions a conversation began with
// (harness.Info.ResumeKeepsHint) resumes it only while the rules and the role it
// began with are what holds now (holdsTold). Else the turn starts a fresh child, told
// as any first turn is, with the earlier turns as text (next).
//
// Keep the text the same across a session's turns: own replay and the
// vendor's prompt cache rely on it. A session's working folder and runner never
// change.

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/notice"
)

// Rules are the rules one key holds for the keys below it: its id, and its text.
type Rules struct{ Key, Text string }

// MaxTold bounds what a turn is told of its agent, the rules above it and its
// role together, in bytes. Nothing is cut: a turn over it does not start
// (ToldTooMuch).
const MaxTold = 64 << 10

// toldText is what a turn is told of its agent: the rules of each key above the
// agent's own, in the order given, the root key's first, then its name and role.
func toldText(rules []Rules, name, description string) string {
	return joinText(rulesText(rules), agentText(name, description))
}

// rulesText is rules as a turn is told them, each whole and under the id of the
// key that holds it, so the record says where each came from.
func rulesText(rules []Rules) string {
	var parts []string
	for _, r := range rules {
		if t := strings.TrimSpace(r.Text); t != "" {
			parts = append(parts, "Rules from the key "+r.Key+", which is above yours:\n\n"+t)
		}
	}
	return joinText(parts...)
}

// ToldTooMuch is why a turn does not start when what it is told of its agent is
// over MaxTold, or "".
func ToldTooMuch(rules []Rules, name, description string) string {
	n := len(toldText(rules, name, description))
	if n <= MaxTold {
		return ""
	}
	return "The rules of the keys above this agent and its role hold " + strconv.Itoa(n) + " bytes together, and a turn is told at most " +
		strconv.Itoa(MaxTold) + " (64 KiB). Nothing was cut, so the turn did not start. Shorten the rules of a key above the agent, or its role, then send again."
}

// maxArg is the longest one argument of a program may be, in bytes, with the NUL
// that ends it: Linux's MAX_ARG_STRLEN. A Mac takes more. The same rule holds on
// both, so a turn is told in one way wherever it runs.
const maxArg = 128 << 10

// argsFit says each argument h is given for t is one Linux takes. What a harness
// keeps in files (harness.ArgFiler) or reads on its stdin is no argument.
func argsFit(h harness.Harness, t harness.Turn) bool {
	if _, ok := h.(harness.ArgFiler); ok {
		return true
	}
	return !slices.ContainsFunc(h.Args(t), func(a string) bool { return len(a) >= maxArg })
}

// holdsTold says a conversation that began with these instructions
// (store.Continuation's ResumeTold) was told told, by the flag or in its message.
// told is "" for a turn with no saved agent, which is told its own facts alone.
func holdsTold(began []string, told string) bool {
	if told == "" {
		return slices.ContainsFunc(began, func(p string) bool { return strings.HasPrefix(p, contextText(turnTextOpens)) })
	}
	return slices.Contains(began, contextText(told)) || slices.Contains(began, notice.Told(told))
}

// toldNow opens each message that tells the rules and the role where earlier ones may
// have: for a tool with no instruction flag, and in a conversation begun outside
// AgentBus. noRulesNow stands for the rules when there are none. What an earlier message
// told stays in the conversation, so each says that only its own text holds.
const (
	toldNow    = "Only these rules and this role hold for you now, in place of any you were told earlier in this conversation."
	noRulesNow = "No key above yours has rules now."
)

// toldFirst is the rules and the role as they go before the rest of a turn's message,
// and more, what else it must tell.
// When the turn is under no rules and this would stop what message does without it,
// first is "" and leftOut says why, for the record (turn.started's unkept): the message
// would no longer start with a command of h's own (harness.Info.SlashCommands), or
// would be longer than h can be given. A turn under rules is always told. resumed says
// its conversation may hold rules of an earlier turn.
func toldFirst(h harness.Harness, rules []Rules, name, description, more, message string, resumed bool) (first, leftOut string) {
	i, held := h.Info(), rulesText(rules)
	if i.ResumeKeepsHint && !resumed {
		first = notice.Told(toldText(rules, name, description)) // a change starts a fresh child
	} else {
		now := held
		if now == "" {
			now = noRulesNow
		}
		first = notice.Told(joinText(toldNow, now, agentText(name, description), more))
	}
	if held != "" {
		return first, ""
	}
	untold := "this turn was not told its agent's role"
	if resumed {
		untold += ", nor that any rules it was told earlier in this conversation have ended"
	}
	if i.SlashCommands && strings.HasPrefix(message, "/") {
		return "", ownCommand(i) + untold + "."
	}
	if !argsFit(h, harness.Turn{Prompt: first + message}) {
		return "", "The message leaves no room for more in the one argument " + i.Label + " takes it in: " + untold + "."
	}
	return first, ""
}

// askedFirst is asks, who asked for the turn, as it goes before the message of a turn
// its tool resumes, whose instructions are those of its conversation's start. leftOut
// is as toldFirst's.
func askedFirst(h harness.Harness, asks, message string) (first, leftOut string) {
	if i := h.Info(); asks != "" && i.SlashCommands && strings.HasPrefix(message, "/") {
		return "", ownCommand(i) + "this turn was not told who asked for it."
	}
	if asks == "" {
		return "", ""
	}
	return notice.Told(asks), ""
}

func ownCommand(i harness.Info) string {
	return i.Label + " runs a message that starts with / as its own command, so AgentBus put nothing before it: "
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

// memoryText is what a turn is told of its agent's memory files: that the ones
// in config, its tool's config folder, are copies, and where a change made there
// goes. "" for an agent with none.
func memoryText(config, kept string, memory map[string]string) string {
	if len(memory) == 0 {
		return ""
	}
	return "Your memory files " + strings.Join(slices.Sorted(maps.Keys(memory)), ", ") + " in " + config +
		" are copies of what AgentBus holds, and are written again at each turn's start. Do not edit them there: your next turn moves a changed file to " + kept + "."
}

// turnTextOpens opens turnText.
const turnTextOpens = "You run in AgentBus, in session "

// turnText is what a turn cannot learn elsewhere: the session it is in, where
// it works (placeText), and how it reaches AgentBus. tools says the turn has
// the agentbus MCP tools. It names few facts and points to the tools' own
// descriptions and the guide (/docs/llms.txt) for the rest, so each fact has
// one owner.
func turnText(session, place string, tools bool) string {
	how := noToolsText
	if tools {
		how = toolsText
	}
	return turnTextOpens + session + ". " + place + "\n" + how
}

// placeText is where the turn works: folder, its working folder, and runner,
// the name of the runner that holds it ("" when the service has none). A turn
// with no working folder has "" for folder: it runs in its session's scratch.
func placeText(folder, runner string) string {
	on := ""
	if runner != "" {
		on = " on the runner " + runner
	}
	if folder == "" {
		return "You have no working folder of the person's. You work in the session's scratch folder" + on + ", your current folder: files there last until the session is archived."
	}
	return "Your working folder is " + folder + on + ". It is the person's own: your edits land there at once."
}

// toolsText is told to a turn with the agentbus MCP tools. It names no route
// or rule: each tool describes itself, and the guide holds the rest
// (run_command for long commands, stopping a turn).
const toolsText = `AgentBus gives you tools to work with other agents and with AgentBus itself. Each tool says what it does; for everything else, read the guide (read_api /docs/llms.txt).
Work you hand to others comes back as a later turn: don't wait for it.`

// noToolsText is told to a turn without them: the harness takes no tool
// server. Such a turn cannot
// reach AgentBus at all: an agent reaches it through tools only.
const noToolsText = `This turn has no AgentBus tools, so it cannot reach AgentBus: it cannot ask other agents or read the record.`

// ToolServerInstructions is the tool server's own instructions (POST
// /api/v0/mcp, initialize), which a harness may show its model. It describes
// the tools only, to a turn and to an assistant with a key alike: where a turn
// works is its context's to say (placeText), once.
const ToolServerInstructions = "AgentBus tools. Each tool says what it does; the guide to everything else is read_api /docs/llms.txt."
