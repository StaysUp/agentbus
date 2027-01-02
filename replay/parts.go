package replay

// The one parser. Every caller that needs to know what a request holds (the
// splice, the notes, the verdict on a compaction, the history built from a
// stored call, the budget's standing context) reads it from request, which
// format.parts makes, and from nothing else. Before it, each caller had its
// own check of the request's shape (personsMessage, mainLayout,
// freshLayout, hasPrompt, read, parse), and review found a new case one of
// them missed, round after round (CodeRabbit, 2026-12-01 to 12-14: the
// "@path" layout, the reminder layout, a note between the person's message
// and the system message, environment reminders counted as standing
// context). So the shape is read once, in one place per format.
//
// Two functions per format only take a body apart, without reading its
// shape: split for a request as it comes, splitCall for a stored call's
// pieces. Then parts reads the shape, the same for both.

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode"

	"github.com/staysup/agentbus/adapter/openai"
	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/store"
)

// input is a request taken apart, before its shape is read: its top-level
// fields in order (a stored call's other fields, store.CallContext.Request),
// its system prompt's blocks, its conversation and its tool definitions.
type input struct {
	fields []body.Field
	system []json.RawMessage
	msgs   []json.RawMessage
	tools  []json.RawMessage
}

// request is one model request as the one parser read it (format.parts).
type request struct {
	fields []body.Field
	// system is the system prompt's blocks (Claude Code: the system field,
	// its billing header first); msgs the conversation: messages, or input
	// items.
	system []json.RawMessage
	msgs   []json.RawMessage
	// tools is how many tools it offers.
	tools int
	// id is its main-thread identity.
	id string

	// What it holds of the turn's prompt.
	//
	// prompted: a user message carries the prompt. main: it has the main
	// thread's layout, which fixes the main thread's identity (the oldest
	// such request) and is never compacted. fresh: it has the layout a fresh
	// process sends on its turn. summarised: it carries a compaction's sign,
	// the harness's summary in place of the conversation (format.summarised
	// in order.go); only a request that is not fresh and carries it is
	// compacted.
	prompted, main, fresh, summarised bool
	// at is where a fresh request has its parts (Claude Code's freshLayout;
	// for the others only at.at, the prompt's message).
	at freshAt
}

// side says the request is a side call that offers the model no tools: the
// gateway's first rule for a side call (gateway sideCall, which marks its
// events side), read from this parser's count of the request's tools. A side
// call is never the main thread's and never fixes its identity: it goes on
// as the harness sent it, with no history and no note. A request that offers
// tools on another line (gateway offLine) still comes here, and isMain
// judges it.
func (q request) side() bool { return q.tools == 0 }

// OffersTools says piece, of kind, of a stored call offers the model a tool:
// a tool definition, or one of codex's input items that names tools. A call
// with no such piece is a side call (request.side), and such a call alone
// never makes a turn one the model read (notReached). It is for a reader that
// has a call's pieces one at a time, control's walk of a turn (jobs).
func OffersTools(kind string, piece json.RawMessage) bool {
	switch kind {
	case body.Tool:
		return true
	case body.InputItem:
		return len(openai.ToolNames(nil, []json.RawMessage{piece})) > 0
	}
	return false
}

// parse reads a request as it comes; ok is false for a body that is not
// this format's, which passes unchanged.
func (r *Replayer) parse(data []byte, prompt string) (request, bool) {
	in, ok := r.f.split(data)
	if !ok {
		return request{}, false
	}
	return r.f.parts(in, prompt), true
}

// readCall reads a stored call the same way. prompts are the forms its turn's
// prompt may have in it (turnInfo.forms): it is read by the one it holds last.
func (r *Replayer) readCall(c store.CallContext, prompts ...string) request {
	in, prompt := r.f.splitCall(c), prompts[0]
	if len(prompts) > 1 {
		if i := personAt(r.f, in.msgs, prompts...); i >= 0 && !r.f.isPrompt(in.msgs[i], prompt) {
			prompt = prompts[1]
		}
	}
	return r.f.parts(in, prompt)
}

// splitFields takes a body apart into its top-level fields, the list under
// conv and the lists of tools (every key of tools counted).
func splitFields(data []byte, conv string, sys string, tools ...string) (input, bool) {
	fields, err := body.Fields(data)
	if err != nil {
		return input{}, false
	}
	in := input{fields: fields}
	var convRaw json.RawMessage
	for _, f := range fields {
		switch {
		case f.Key == conv:
			convRaw = f.Value
		case sys != "" && f.Key == sys:
			if els, ok := body.Elements(f.Value); ok {
				in.system = els
			} else {
				in.system = []json.RawMessage{f.Value}
			}
		default:
			for _, k := range tools {
				if f.Key == k {
					els, _ := body.Elements(f.Value)
					in.tools = append(in.tools, els...)
				}
			}
		}
	}
	msgs, ok := body.Elements(convRaw)
	if !ok {
		return input{}, false
	}
	in.msgs = msgs
	return in, true
}

// splitPieces takes a stored call apart: its other fields, and its pieces by
// kind (conv the kind of its conversation's).
func splitPieces(c store.CallContext, conv string) input {
	in := input{}
	in.fields, _ = body.Fields(c.Request)
	for _, p := range c.Pieces {
		switch p.Kind {
		case conv:
			in.msgs = append(in.msgs, p.JSON)
		case body.System:
			in.system = append(in.system, p.JSON)
		case body.Tool:
			in.tools = append(in.tools, p.JSON)
		}
	}
	return in
}

// Claude Code (Anthropic Messages).

func (claude) split(data []byte) (input, bool) {
	return splitFields(data, "messages", "system", "tools")
}

func (claude) splitCall(c store.CallContext) input { return splitPieces(c, body.Message) }

// parts: the system prompt names the main thread (identityOf, its billing
// header left out). The person's message, Claude Code's trailing
// role-system message and the reminders of its first user message are where
// freshLayout finds them, in either of its two layouts. The main layout is
// the prompt with a role-system message anywhere, or with one of Claude
// Code's reminders in a user message, as its reminder layout carries them: a
// stored request of a replayed turn has the earlier turns' history in front
// of the prompt, so this looks at the whole request, not at where a fresh
// one puts the prompt (Codex review, 2026-12-14: a reminder-only session
// could not go past its second turn). A prompt that runs a command is
// carried by the block that names it (claudePrompt).
func (claude) parts(in input, prompt string) request {
	req := request{fields: in.fields, system: in.system, msgs: in.msgs, tools: len(in.tools), id: identityOf(in.system)}
	req.prompted = hasPromptBy(in.msgs, prompt, claudePrompt)
	req.at, req.fresh = freshLayout(in.msgs, prompt)
	if req.prompted {
		for _, m := range in.msgs {
			switch role(m) {
			case "system":
				req.main = true
			case "user":
				blocks, _ := body.Elements(field(m, "content"))
				for _, b := range blocks {
					req.main = req.main || isReminder(b)
				}
			}
		}
	}
	req.summarised = !req.fresh && claude{}.summarised(req, prompt)
	return req
}

// claudePrompt says text carries the turn's prompt as Claude Code sends it:
// the prompt itself, or the block that names the command a prompt runs
// (commandBlock).
func claudePrompt(text, prompt string) bool {
	if samePrompt(text, prompt) {
		return true
	}
	cmd := commandBlock(prompt)
	return cmd != "" && samePrompt(text, cmd)
}

// commandBlock is the text block Claude Code sends in place of a prompt that
// runs a slash command or a skill ("/name arguments"), or "" when the prompt
// does not start with a slash. A space, tab or line break before the slash
// runs no command: Claude Code sends that prompt as typed (2.1.352,
// 2026-12-20). The name runs from the slash to the first space, tab or line
// break, and the arguments are the rest, their outer spaces cut; with none,
// their tag is left out. The command's own text, the
// arguments filled in, follows in a block of its own. A prompt that names no
// command it knows goes as it is. Read off Claude Code 2.1.352 on 2026-12-18
// against a local listener, for a command of the project, one in a subfolder
// (/team:review), one of the user's, one of a plugin (/plugin:name) and a
// skill. Before, own replay refused every request of such a turn after a
// session's first. A built-in command such as /review sends only its own
// text, with no block that names it, so it is not read as the prompt.
func commandBlock(prompt string) string {
	name, ok := strings.CutPrefix(prompt, "/")
	if !ok {
		return ""
	}
	args := ""
	if i := strings.IndexFunc(name, unicode.IsSpace); i >= 0 {
		name, args = name[:i], strings.TrimSpace(name[i:])
	}
	if name == "" {
		return ""
	}
	b := "<command-message>" + name + "</command-message>\n<command-name>/" + name + "</command-name>\n"
	if args != "" {
		b += "<command-args>" + args + "</command-args>\n"
	}
	return b
}

// codex (OpenAI Responses).

func (codex) split(data []byte) (input, bool) { return splitFields(data, "input", "", "tools") }

func (codex) splitCall(c store.CallContext) input { return splitPieces(c, body.InputItem) }

// parts: the thread id names the main thread. The tools are those the
// adapter names (openai.ToolNames): the tools list, codex's additional_tools
// item and a tool search's output. The main layout is the prompt with no
// compaction; the fresh one, context items only, then the turn's prompt as
// the first user.text item, and no compaction anywhere: cut by item kinds,
// never by text, which is only compared with the turn's prompt.
func (codex) parts(in input, prompt string) request {
	req := request{fields: in.fields, msgs: in.msgs, tools: len(openai.ToolNames(in.tools, in.msgs)), id: threadOf(in.fields)}
	compacted := false
	for _, it := range in.msgs {
		compacted = compacted || openai.IsCompaction(it)
	}
	if strings.TrimSpace(prompt) != "" {
		for _, it := range in.msgs {
			if openai.IsPrompt(it) {
				if s, ok := openai.PromptText(it); ok && samePrompt(s, prompt) {
					req.prompted = true
				}
			}
		}
	}
	req.main = req.prompted && !compacted
	req.summarised = compacted
	req.at.at = -1
	for i, it := range in.msgs {
		if openai.IsPrompt(it) {
			req.at.at = i
			break
		}
	}
	if p := req.at.at; p >= 0 && !compacted {
		req.fresh = true
		for _, it := range in.msgs[:p] {
			if _, _, ok := openai.ContextKey(it); !ok {
				req.fresh = false
			}
		}
		if s, ok := openai.PromptText(in.msgs[p]); !ok || !samePrompt(s, prompt) {
			req.fresh = false
		}
	}
	return req
}

// OpenCode (Chat Completions).

func (chatCompletions) split(data []byte) (input, bool) {
	return splitFields(data, "messages", "", "tools", "functions")
}

func (chatCompletions) splitCall(c store.CallContext) input { return splitPieces(c, body.Message) }

// parts: its system and developer messages name the main thread. The main
// layout is the prompt in a user message; the fresh one, the system and
// developer messages, then the prompt as a user message, then only the
// turn's own tool loop and the notes the gateway added to it.
func (c chatCompletions) parts(in input, prompt string) request {
	var id []json.RawMessage
	for _, m := range in.msgs {
		if r := role(m); r == "system" || r == "developer" {
			id = append(id, m)
		}
	}
	req := request{fields: in.fields, msgs: in.msgs, tools: len(in.tools), id: chatIdentity(id)}
	req.prompted = hasPrompt(in.msgs, prompt)
	req.main = req.prompted
	req.at.at = chatPromptAt(in.msgs, prompt)
	if p := req.at.at; p >= 0 {
		req.at.n = slices.IndexFunc(userTexts(in.msgs[p]), func(s string) bool { return samePrompt(s, prompt) })
		req.fresh = true
		for _, m := range in.msgs[p+1:] {
			switch role(m) {
			case "assistant", "tool", "function":
			case "user":
				// A note the gateway added to an earlier call of the turn
				// (notes.go), as the call is kept: part of its tool loop.
				req.fresh = req.fresh && isNote(m)
			default:
				req.fresh = false
			}
		}
	}
	req.summarised = !req.fresh && c.summarised(req, prompt)
	return req
}

// The helpers of claude.parts, which no other code calls.

// freshAt is where a fresh Claude Code request has its parts.
type freshAt struct {
	// text is the prompt's text block's text value; at is the message that
	// holds it, the last of the person's messages, and n its place there, as
	// promptTexts counts.
	text  json.RawMessage
	at, n int
	// end is where the person's message, and AgentBus's notes after it,
	// end: the first message of the rest of the request. sys is the first
	// role-system message (end-1), or -1 in the reminder layout.
	end, sys int
	// after are the blocks of message at after the prompt's: in the
	// reminder layout, the environment and Claude Code's other reminders;
	// for a prompt that runs a command, the command's text first.
	// env are the reminders in front of the prompt that hold the
	// environment, in the reminder layout: the rest in front of it is
	// standing context the history already holds.
	after, env []json.RawMessage
}

// freshLayout checks a fresh Claude Code request's layout. Claude Code has
// two:
//   - the system layout: the person's message, then a role-system message
//     with the environment. The person's message is every user message
//     before that system message (personsMessage), and the last of them is a
//     list whose last block is the text of the turn's prompt. AgentBus's notes
//     may stand between the two (place puts a note before a trailing system
//     message).
//   - the reminder layout, with no role-system message at all: what the
//     system messages held is a <system-reminder> block inside a user
//     message, the environment in the person's message. Claude Code 2.1.341
//     sends it after the API refused a role-system message
//     (system_role_misplaced), for the rest of its process, and to a model
//     without system-role messages (2026-12-14, the 94 refused calls). The
//     person's message holds the turn's prompt as a text block, Claude Code's
//     reminders in front of it, and only reminders after it.
//
// In either layout, a prompt that runs a command has no block of its own
// text: the block that names the command (commandBlock) stands where the
// prompt's would, and the command's own text follows it.
func freshLayout(msgs []json.RawMessage, prompt string) (freshAt, bool) {
	end, sys := personsMessage(msgs), -1
	if end >= 1 {
		sys, end = end, end+1
	} else {
		for _, m := range msgs {
			if role(m) == "system" {
				return freshAt{}, false
			}
		}
		end = leadingUser(msgs)
		if end < 1 || role(msgs[0]) != "user" {
			return freshAt{}, false
		}
	}
	last := end
	if sys >= 0 {
		last = sys
	}
	at := last - 1
	for at >= 0 && isClaudeNote(msgs[at]) {
		at--
	}
	if at < 0 {
		return freshAt{}, false
	}
	blocks, ok := body.Elements(field(msgs[at], "content"))
	if !ok || len(blocks) == 0 {
		return freshAt{}, false
	}
	p := len(blocks) - 1
	if sys < 0 {
		// The prompt's block, then reminders only; and a reminder of
		// Claude Code's somewhere in the person's message, which no side
		// call carries. A prompt may read like one.
		for p >= 0 && isReminder(blocks[p]) && !claudePrompt(textOf(field(blocks[p], "text")), prompt) {
			p--
		}
		reminded := p < len(blocks)-1
		for _, b := range blocks[:max(p, 0)] {
			reminded = reminded || isReminder(b)
		}
		if p < 0 || !reminded {
			return freshAt{}, false
		}
	}
	// A command's text is the last text block: the block before it names
	// the command, and stands for the prompt.
	if cmd := commandBlock(prompt); cmd != "" && p > 0 && body.Label(blocks[p], "type") == "text" &&
		body.Label(blocks[p-1], "type") == "text" && samePrompt(textOf(field(blocks[p-1], "text")), cmd) {
		p--
	}
	if body.Label(blocks[p], "type") != "text" {
		return freshAt{}, false
	}
	text := field(blocks[p], "text")
	var s string
	if json.Unmarshal(text, &s) != nil || !claudePrompt(s, prompt) {
		return freshAt{}, false
	}
	var env []json.RawMessage
	if sys < 0 {
		for _, b := range blocks[:p] {
			if isReminder(b) && strings.Contains(textOf(field(b, "text")), envHeader) {
				env = append(env, b)
			}
		}
	}
	return freshAt{text: text, at: at, n: p, end: end, sys: sys, after: blocks[p+1:], env: env}, true
}

// isReminder says b is a text block of Claude Code's own context.
func isReminder(b json.RawMessage) bool {
	return body.Label(b, "type") == "text" && strings.HasPrefix(textOf(field(b, "text")), reminderMark)
}

// personsMessage is the index of a fresh request's first system message
// when only user messages come before it, which are then the person's
// message; -1 otherwise. Claude Code sends the person's message as one user
// message, unless the prompt names a file that exists in the folder ("@path",
// as CodeRabbit's review comments do): then it puts that file's read in
// front of the prompt, and its first block, the Read call, in a user
// message of its own (2.1.333, seen 2026-12-01 against a local listener:
// [user: Read call] [user: Read result, the context blocks, the prompt]
// [system]). Read as a single message, such a request was not fresh, and
// every replayed turn whose prompt named a file was refused six times and
// ended with exit 1 (12 turns on 2.1.332 and 2.1.333, 2026-11-30 to
// 2026-12-01).
func personsMessage(msgs []json.RawMessage) int {
	for i, m := range msgs {
		switch role(m) {
		case "user":
		case "system":
			return i
		default:
			return -1
		}
	}
	return -1
}

// promptTexts, for each format: the texts isPrompt compares with a prompt,
// read as isPrompt reads them (segments), each at its part's place in m
// (opening.n).

func (claude) promptTexts(m json.RawMessage) []string { return userTexts(m) }

func (chatCompletions) promptTexts(m json.RawMessage) []string { return userTexts(m) }

// codex's also hold a user message of no kinds, as AgentBus writes the prompt of
// a turn that never reached the model (prompt).
func (codex) promptTexts(m json.RawMessage) []string {
	if !openai.IsPrompt(m) && (role(m) != "user" || openai.Kinds(m) != nil) {
		return nil
	}
	if s, ok := openai.PromptText(m); ok {
		return []string{s}
	}
	return nil
}
