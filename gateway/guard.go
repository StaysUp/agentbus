package gateway

// The guard refuses a shell command a run's turn may never run: an entry of
// forbid in permissions.toml. It works on the model's reply, before the agent
// sees the call, for Claude Code (Anthropic Messages, its Bash and Monitor
// tools) and codex (OpenAI Responses, its exec tool).
//
// The method was measured with real agents (Claude Code 2.1.319 on sonnet,
// codex-cli 0.164.0, 2026-11-08): the tool call's name is renamed in the
// reply, to AgentBusRefused_<name>, so the agent has no such tool and does
// not run it. On every later request the gateway puts the real name back and
// replaces that call's output with a plain refusal naming the rule. Both
// agents accepted it and did not try another route. The prefix is the only
// marker, so the history is fixed on any request that carries it, whatever
// turn it belongs to.
//
// A call is held from its first event until its last, the shortest span that
// shows the whole command before the agent can act on it: codex runs a call
// at its response.output_item.done, not at the reply's end. Nothing else is
// held. Unstreamed replies are guarded too: Claude Code sends one after a
// stream has been idle 300 seconds.
//
// The guard reads text. A command built at run time, or run from a script
// written earlier, is not seen. It guards against mistakes and is no security
// boundary (SECURITY.md); for one, also leave out what the command needs, such
// as push credentials.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/staysup/agentbus/adapter"
	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
)

// Guard gives a run's turn's command rules, for the gateway to decide every
// shell command the turn runs: forbid entries it may never run, ask entries
// held until a person answers, allow entries that run without asking, the
// command lines allowed once for this turn (an "allow once" on an earlier
// card), and the decision for a command on none of the lists (the unlisted
// default: Ask for a live Sandbox turn, so it is held for a person; Allow for a
// Copy or Direct turn, where nothing waits, and one that is not guarded).
type Guard interface {
	Forbid(session, turn string) []string
	Ask(session, turn string) []string
	Allow(session, turn string) []string
	AllowOnce(session, turn string) []string
	Unlisted(session, turn string) Decision
	// Replaced are the run turn's tools, or modes of them, that another tool
	// replaces (harness.Info.Replacements): a call of one is refused, on any
	// turn, guarded or not, and its refusal names the replacement. None for a
	// turn without the tool server.
	Replaced(session, turn string) []harness.Replacement
}

// SetGuard sets the Guard. Call it before serving.
func (g *Gateway) SetGuard(gd Guard) { g.guard = gd }

// RefusedPrefix marks a refused tool call's name in the reply the agent gets.
const RefusedPrefix = "AgentBusRefused_"

// refusalText is what the model reads in place of a refused call's output.
func refusalText(rule string) string {
	if rule == "" {
		// A command on none of the lists under unlisted = refuse, or a call the
		// gateway no longer remembers (after a restart).
		return "Refused by the AgentBus gateway: this command is not on the allow list and Settings refuse anything else. The command did not run."
	}
	return "Refused by the AgentBus gateway: the Forbid rule " + strconv.Quote(rule) +
		" in Settings matched this command. The command did not run."
}

// replacedText is what the model reads in place of a call a replacement
// refused: what is replaced (the tool, or the tool in its mode only, so the
// model knows the tool itself still works) and the harness's own words for
// what to do instead.
func replacedText(r harness.Replacement) string {
	what := r.Tool
	if !r.Whole() {
		what += " with " + r.Field + "=" + r.Value
	}
	return "Refused by the AgentBus gateway: " + what + " is replaced by " + r.By + " here. " + r.Why + " The call did not run."
}

// replacedCall is the replacement that takes a call of the tool name with any
// of inputs: a whole tool by its name, a mode when an input's field holds the
// mode's value, compared as JSON values (jsonEqual). A mode whose Value is no
// JSON takes no call; the harness's tests refuse such an entry.
//
// The guard reads only the API formats it parses (Anthropic's tool_use and
// OpenAI's call items, decideCandidates): a replacement takes a call of
// either alike. A harness whose entries need another format needs that
// format read here first, or its entries take nothing. The input it matched is given back, or the first one for a
// whole tool (nil when there is none).
func replacedCall(rs []harness.Replacement, name string, inputs []json.RawMessage) (harness.Replacement, json.RawMessage, bool) {
	for _, r := range rs {
		if r.Tool != name {
			continue
		}
		if r.Whole() {
			var in json.RawMessage
			if len(inputs) > 0 {
				in = inputs[0]
			}
			return r, in, true
		}
		var want any
		if decodeJSON([]byte(r.Value), &want) != nil {
			continue
		}
		for _, in := range inputs {
			var obj map[string]any
			if decodeJSON(in, &obj) != nil {
				continue
			}
			if v, ok := obj[r.Field]; ok && jsonEqual(v, want) {
				return r, in, true
			}
		}
	}
	return harness.Replacement{}, nil, false
}

// jsonEqual compares two values decoded with decodeJSON as JSON values:
// numbers by their value, so 3, 3.0 and 3e0 are one number, and objects and
// arrays member by member.
func jsonEqual(a, b any) bool {
	switch x := a.(type) {
	case json.Number:
		y, ok := b.(json.Number)
		if !ok {
			return false
		}
		rx, okx := new(big.Rat).SetString(x.String())
		ry, oky := new(big.Rat).SetString(y.String())
		return okx && oky && rx.Cmp(ry) == 0
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !jsonEqual(x[i], y[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, v := range x {
			w, ok := y[k]
			if !ok || !jsonEqual(v, w) {
				return false
			}
		}
		return true
	}
	return a == b
}

// refusals remembers the refusal text for each refused call id (a forbid rule's
// text, or an ask command's "waiting for a person" text), for fixHistory to put
// in place of the call's output. A call it does not know, as after a restart,
// gets a generic refusal.
type refusals struct {
	mu sync.Mutex
	m  map[string]string
}

// maxRefusals bounds the memory; past it the oldest names are forgotten.
const maxRefusals = 4096

func (r *refusals) add(id, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m == nil || len(r.m) >= maxRefusals {
		r.m = map[string]string{}
	}
	r.m[id] = text
}

// text is the refusal a call id was refused with, or the generic refusal when
// the call is not known.
func (r *refusals) text(id string) string {
	r.mu.Lock()
	t := r.m[id]
	r.mu.Unlock()
	if t == "" {
		return refusalText("")
	}
	return t
}

// decodeJSON reads b keeping numbers as written.
func decodeJSON(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	return d.Decode(v)
}

// encodeJSON writes v without escaping <, > and &.
func encodeJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	e := json.NewEncoder(&buf)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// fixHistory puts back the real name of every refused call in a request and
// replaces its output with the refusal. ok is false when nothing changed.
//
// Only the refused calls and their outputs change. Every other byte of the
// request stays as the agent sent it: the system prompt, the tools and every
// other message, and the order of the keys inside a changed block. Replay
// names a turn's main thread by its system prompt's bytes and compares a
// fresh request's items with the history's byte for byte, and the vendor
// caches the request's prefix by its bytes. Decoding the whole request and
// encoding it again sorted every object's keys, so after one refusal the rest
// of the turn read as another thread (#247, 2026-12-06).
func (g *Gateway) fixHistory(vendor string, raw []byte) ([]byte, bool) {
	if !bytes.Contains(raw, []byte(RefusedPrefix)) {
		return raw, false
	}
	// The list of the conversation, the keys of a call's id and of its
	// output's, and how each block of it is reached: Anthropic's are the
	// content blocks of each message, OpenAI's the input items themselves.
	var list, idKey, outputIDKey string
	var isCall, isOutput func(typ string) bool
	var setOutput func(fs []body.Field, text json.RawMessage) []body.Field
	switch vendor {
	case "anthropic":
		list, idKey, outputIDKey = "messages", "id", "tool_use_id"
		isCall = func(t string) bool { return t == "tool_use" }
		isOutput = func(t string) bool { return t == "tool_result" }
		setOutput = func(fs []body.Field, text json.RawMessage) []body.Field {
			return setField(setField(fs, "content", text), "is_error", json.RawMessage("true"))
		}
	case "openai":
		list, idKey, outputIDKey = "input", "call_id", "call_id"
		isCall = func(t string) bool { return isCallItem(t) }
		isOutput = func(t string) bool { return strings.HasSuffix(t, "_call_output") }
		setOutput = func(fs []body.Field, text json.RawMessage) []body.Field {
			// A plain string: codex sent a list of parts, and the API
			// took the string every time (2026-11-08).
			return setField(fs, "output", text)
		}
	default:
		return raw, false
	}
	top, err := body.Fields(raw)
	if err != nil {
		return raw, false
	}
	at := slices.IndexFunc(top, func(f body.Field) bool { return f.Key == list })
	if at < 0 {
		return raw, false
	}
	// blocks edits every block of the conversation, keeping the bytes of
	// each one edit leaves as it is.
	blocks := func(edit func([]body.Field) ([]body.Field, bool)) {
		block := func(b json.RawMessage) (json.RawMessage, bool) { return editObject(b, edit) }
		if vendor == "anthropic" {
			top[at].Value, _ = editArray(top[at].Value, func(msg json.RawMessage) (json.RawMessage, bool) {
				return editObject(msg, func(fs []body.Field) ([]body.Field, bool) {
					i := slices.IndexFunc(fs, func(f body.Field) bool { return f.Key == "content" })
					if i < 0 {
						return fs, false
					}
					content, ok := editArray(fs[i].Value, block)
					fs[i].Value = content
					return fs, ok
				})
			})
		} else {
			top[at].Value, _ = editArray(top[at].Value, block)
		}
	}
	ids := map[string]bool{}
	blocks(func(fs []body.Field) ([]body.Field, bool) {
		if !isCall(stringField(fs, "type")) {
			return fs, false
		}
		real, ok := strings.CutPrefix(stringField(fs, "name"), RefusedPrefix)
		if !ok {
			return fs, false
		}
		if id := stringField(fs, idKey); id != "" {
			ids[id] = true
		}
		return setField(fs, "name", jsonText(real)), true
	})
	if len(ids) == 0 {
		return raw, false
	}
	blocks(func(fs []body.Field) ([]body.Field, bool) {
		id := stringField(fs, outputIDKey)
		if !isOutput(stringField(fs, "type")) || !ids[id] {
			return fs, false
		}
		return setOutput(fs, jsonText(g.refused.text(id))), true
	})
	return body.Object(top), true
}

// editObject edits the JSON object raw field by field. ok is false, and raw
// is given back as it is, when edit changed nothing or raw is no object.
func editObject(raw json.RawMessage, edit func([]body.Field) ([]body.Field, bool)) (json.RawMessage, bool) {
	fs, err := body.Fields(raw)
	if err != nil {
		return raw, false
	}
	fs, ok := edit(fs)
	if !ok {
		return raw, false
	}
	return body.Object(fs), true
}

// editArray edits each element of the JSON array raw, keeping the bytes of
// every element edit leaves as it is. ok is false, and raw is given back as
// it is, when edit changed none or raw is no array.
func editArray(raw json.RawMessage, edit func(json.RawMessage) (json.RawMessage, bool)) (json.RawMessage, bool) {
	els, ok := body.Elements(raw)
	if !ok {
		return raw, false
	}
	changed := false
	for i, e := range els {
		if out, ok := edit(e); ok {
			els[i], changed = out, true
		}
	}
	if !changed {
		return raw, false
	}
	var b bytes.Buffer
	b.WriteByte('[')
	for i, e := range els {
		if i > 0 {
			b.WriteByte(',')
		}
		b.Write(e)
	}
	b.WriteByte(']')
	return b.Bytes(), true
}

// stringField is the string value of key in fs, "" when it has none.
func stringField(fs []body.Field, key string) string {
	for _, f := range fs {
		if f.Key == key {
			var s string
			if json.Unmarshal(f.Value, &s) == nil {
				return s
			}
			return ""
		}
	}
	return ""
}

// setField sets key to v in place, or adds it last when fs has no key.
func setField(fs []body.Field, key string, v json.RawMessage) []body.Field {
	for i, f := range fs {
		if f.Key == key {
			fs[i].Value = v
			return fs
		}
	}
	return append(fs, body.Field{Key: key, Value: v})
}

func isCallItem(t any) bool {
	return t == "custom_tool_call" || t == "function_call" || t == "local_shell_call"
}

// claudeShellTools are Claude Code's tools that run a shell command, by exact
// name, and the input field that holds it. Bash is the shell tool (2.1.319).
// Monitor runs a command in the background, and the Claude Code docs say it
// "uses the same permission rules as Bash" (tools reference, read 2026-11-29),
// so the --allowedTools Bash a Sandbox turn starts with covers it too, and the
// gateway must read its command as it reads Bash. Monitor's ws input opens a
// WebSocket and has no command, so it gives none. PowerShell is left out: on
// Linux, macOS and WSL, where AgentBus runs, it is opt-in and needs pwsh, a
// Sandbox turn is not allowed it, and the classifier parses POSIX shell, not
// PowerShell.
var claudeShellTools = map[string]string{"Bash": "command", "Monitor": "command"}

// commandsOf returns the shell commands of one tool call, by vendor and tool.
// A tool that runs no shell command gives none.
func commandsOf(vendor string, item map[string]any) []string {
	if vendor == "anthropic" {
		name, _ := item["name"].(string)
		field, ok := claudeShellTools[name]
		if !ok {
			return nil
		}
		in, _ := item["input"].(map[string]any)
		if c, ok := in[field].(string); ok {
			return []string{c}
		}
		return nil
	}
	switch item["type"] {
	case "custom_tool_call":
		// codex-cli 0.164.0 runs commands through its custom tool exec, a
		// JavaScript program calling tools.exec_command({cmd: …}).
		if s, ok := item["input"].(string); ok && item["name"] == "exec" {
			return execCommands(s)
		}
	case "function_call":
		// A function tool with a cmd or command argument, such as codex's
		// exec_command or shell, or CommandLine, agy's run_command (gemini).
		s, _ := item["arguments"].(string)
		var args map[string]any
		if decodeJSON([]byte(s), &args) == nil {
			for _, k := range []string{"cmd", "command", "CommandLine"} {
				if c := commandValue(args[k]); c != "" {
					return []string{c}
				}
			}
		}
	case "local_shell_call":
		if a, ok := item["action"].(map[string]any); ok {
			if c := commandValue(a["command"]); c != "" {
				return []string{c}
			}
		}
	}
	return nil
}

// ToolCommands are the shell commands of a stored tool.requested, read the
// way the guard reads a call: vendor, tool name and input as the record holds
// them. A tool that runs no shell command gives none.
func ToolCommands(vendor, name string, input json.RawMessage) []string {
	item := map[string]any{"name": name}
	var in any
	if decodeJSON(input, &in) != nil {
		return nil
	}
	if vendor == "anthropic" {
		item["input"] = in
		return commandsOf(vendor, item)
	}
	switch v := in.(type) {
	case string:
		// A custom tool's free text, kept as a JSON string (codex's exec).
		item["type"], item["input"] = "custom_tool_call", v
	case map[string]any:
		item["type"], item["arguments"] = "function_call", string(input)
	default:
		return nil
	}
	return commandsOf(vendor, item)
}

// commandValue is a command given as a string or as a list of words, the
// list joined back into a quoted command line.
func commandValue(v any) string {
	switch c := v.(type) {
	case string:
		return c
	case []any:
		words := make([]string, 0, len(c))
		for _, w := range c {
			s, _ := w.(string)
			words = append(words, shellQuote(s))
		}
		return strings.Join(words, " ")
	}
	return ""
}

func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n'\"\\;&|()<>$`*?[]{}!#~") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// guardBody is a reply as the agent gets it: every refused call renamed.
type guardBody struct {
	g         *Gateway
	ex        *exchange
	vendor    string
	rules     Rules    // allow, ask, forbid and the unlisted default
	allowOnce []string // command lines allowed once for this turn
	// replaced: the turn's replaced tools, refused whatever the rules say.
	// commands: the rules or allowOnce decide shell commands at all; a turn
	// guarded only for its replacements runs every command.
	replaced []harness.Replacement
	commands bool
	src      io.ReadCloser
	br       *bufio.Reader
	end      func(error)
	ended    sync.Once

	sniffed bool
	rest    []byte // of the last frame read, the events not yet handled (nextEvent)
	restErr error  // what reading that frame ended with
	out     bytes.Buffer
	err     error

	held    [][]byte
	open    map[string]*openCall // by Anthropic block index or OpenAI item id
	refused map[string]string    // the same keys, refused: the matched rule

	// retained is what held and open together hold now: the bytes of the
	// frames waiting to pass and the tool input built from their deltas. It
	// is bounded by maxRetained, so a block that opens and never closes
	// fails its one call instead of growing for the stream's whole life.
	retained int

	// asked are the ask-matched calls of the reply, collected as it streams.
	// On a streamed reply with a decider the gateway HOLDS them (H1, hold.go):
	// the reply is buffered, pinged, and released on allow or refused on refuse
	// or a 60 s timeout. Without a decider, or on an unstreamed reply, each is
	// refused inline, as before H1. At the reply's end, or when the hold begins,
	// they are recorded as one approval (registerApproval).
	asked      []heldCall
	registered bool
	complete   bool // the reply reached its terminal event (message_stop / response.completed)

	// streamed is true once the reply is sniffed as an SSE stream: an unstreamed
	// (single-JSON) reply has no frame to ping into, so it is refused inline.
	streamed bool
	// H1 hold state (hold.go). hold is the one lifecycle (none -> pending ->
	// active -> done) that replaces the earlier toHold/holding/latch flags.
	// heldKeys are the distinct calls to refuse if the hold ends without an
	// allow. holdID is the approval id the hold polls on — registerApproval sets
	// it for an inline refusal too, but only an ACTIVE hold is ever finalised, so
	// the overlap no longer matters.
	hold                              holdLifecycle
	heldKeys                          []heldKey
	holdID                            string
	holdStart, holdPinged, holdPolled time.Time
	ctx                               context.Context // the request's; its end means the agent disconnected
}

// heldCall is one ask-matched call: the guard's key for it, the model's ids,
// its command and the rule it matched.
type heldCall struct {
	key     string
	callID  string
	name    string
	command string
	rule    string
}

// heldKey is one held tool call to refuse if the hold ends without an allow:
// its guard key, the model's call id, the tool name, the input and the rule its
// first Ask command matched (for the refusal event).
type heldKey struct {
	key    string
	callID string
	name   string
	input  json.RawMessage
	rule   string
}

type openCall struct {
	name, id string
	input    strings.Builder // Anthropic: the partial JSON so far
	start    json.RawMessage // Anthropic: the input content_block_start carried
}

// guardReply wraps src. end runs once, when the guard has read the whole
// reply or the reply is closed: every tool.refused is emitted by then. It is
// handed the guard's terminal error: io.EOF for a reply delivered whole,
// errTooLarge when the guard stopped it for its size, or the read error.
func (g *Gateway) guardReply(ctx context.Context, ex *exchange, rules Rules, allowOnce []string, src io.ReadCloser, end func(error)) io.ReadCloser {
	return &guardBody{g: g, ex: ex, vendor: g.adapter.Vendor(), rules: rules, allowOnce: allowOnce, src: src, end: end,
		replaced: ex.replaced, commands: rules.guards() || len(allowOnce) > 0,
		br: bufio.NewReaderSize(src, 64<<10), open: map[string]*openCall{}, refused: map[string]string{}, ctx: ctx}
}

func (b *guardBody) Close() error {
	// A hold still live when the body is closed — the proxy gave up on a ping
	// write, or tore the request down — ends the approval, so it is not left
	// pending. finish() wins only from a pending or active hold, so an
	// inline-refused reply (which stays holdNone though registerApproval set its
	// holdID) records nothing, and holdStep's own ending and this one stay one
	// winner. The proxy closes the body only after its copy loop's last Read
	// returns, so this never races holdStep.
	if b.hold.finish() {
		b.recordDecided("the agent's connection closed before an answer")
	}
	err := b.src.Close()
	b.finished()
	return err
}

// finished reports the guard's terminal error to its caller once: io.EOF for
// a reply it delivered whole, errTooLarge when it stopped the reply for its
// size (a frame past maxFrame, or retained data past maxRetained), or the
// read error that ended it. The outcome travels with the callback so the
// recorder does not take a reply the guard aborted for one the agent got.
func (b *guardBody) finished() {
	if b.end != nil {
		b.ended.Do(func() { b.end(b.err) })
	}
}

func (b *guardBody) Read(p []byte) (int, error) {
	for b.out.Len() == 0 && b.err == nil {
		if b.hold.state() == holdActive {
			b.holdStep()
		} else {
			b.step()
		}
	}
	if b.err != nil {
		b.finished()
	}
	if b.out.Len() > 0 {
		return b.out.Read(p)
	}
	return 0, b.err
}

// step reads one SSE frame, or the whole of an unstreamed reply. A forbid or
// ask call is renamed as it passes; at the reply's clean end any ask commands
// are recorded as one approval (registerApproval).
func (b *guardBody) step() {
	if !b.sniffed {
		b.sniffed = true
		b.passByteOrderMark()
		// A JSON object is an unstreamed reply; anything else is a stream.
		// codex's replies can come without a Content-Type (2026-11-05).
		// Byte by byte: a stream may send a short first frame and then
		// wait, so Peek never asks for more than the next byte.
		if b.firstByte() == '{' {
			all, err := readBounded(b.br, maxDecoded)
			if err == errTooLarge {
				// A body cut at the bound is not a reply. Parsing the partial
				// JSON could rename half a call, and handing the bytes to the
				// agent would give it a truncated reply it cannot use, so end
				// the call here with the size error like a cut frame.
				b.err = err
				return
			}
			// Decide and rename every call (forbid and ask refuse alike), then,
			// only if the whole reply was read cleanly, record its ask commands
			// as one approval.
			out := b.rewriteJSON(all)
			if err == nil {
				b.registerApproval()
			}
			b.out.Write(out)
			b.err = err
			if b.err == nil {
				b.err = io.EOF
			}
			return
		}
		// Not a JSON object: an SSE stream, which a hold can ping into.
		b.streamed = true
	}
	frame, err := b.nextEvent()
	if err == errTooLarge {
		// A frame cut at the bound is not a reply: it is neither forwarded nor
		// parsed, so a terminal event the cut happened to include cannot start
		// an approval for a reply the agent never gets whole. The call ends
		// here with the size error instead.
		b.err = err
		return
	}
	if len(frame) > 0 {
		b.frame(frame)
		if b.err != nil {
			// The frame ended the call for its size. A read error or EOF that
			// came with it must not turn that into a clean end, and no
			// approval is recorded for a reply the agent never gets whole.
			return
		}
	}
	if err != nil {
		// A hold just began on this frame (the terminal frame and EOF arrived
		// together): the hold owns the buffered reply now, so do not flush it or
		// end the body. The hold runs next; once it flushes, this EOF is read
		// again and ends the body then. Without this, EOF would release the held
		// Ask call unchanged, unapproved.
		if b.hold.state() == holdActive {
			return
		}
		// A PENDING hold has Ask calls buffered but the reply ended before its
		// terminal event, so the hold never went live. It must NOT be flushed
		// unchanged: codex runs a call at response.output_item.done, before
		// response.completed, so an unrefused flush would run the unapproved
		// command even from a cut reply. Refuse the held calls instead — an
		// unapproved command never runs — and record no approval, since an
		// incomplete reply is one no person should be asked to answer.
		if b.hold.state() == holdPending {
			b.hold.finish() // holdPending -> holdDone
			b.refuseHeldAll(holdIncompleteText)
			b.flush()
			b.err = err
			return
		}
		// Only a reply that reached its terminal event records an approval: a
		// stream that ends without message_stop / response.completed (a cut, an
		// error, or a clean EOF after a partial reply) is one the agent discards
		// and whose tool.requested the gateway drops, so recording an approval
		// for it would leave a pending command the agent never really asked.
		if b.complete {
			b.registerApproval()
		}
		b.flush()
		b.err = err
	}
}

// registerApproval records the reply's ask commands as one approval.requested
// event, once. It carries the approval's id, every ask command and the entries
// they matched, so control can list and answer it from the record alone; the
// gateway keeps no state. The person answers later through control's API.
func (b *guardBody) registerApproval() {
	if b.registered || len(b.asked) == 0 {
		return
	}
	b.registered = true
	var commands, rules []string
	seenCmd, seenRule := map[string]bool{}, map[string]bool{}
	for i := range b.asked {
		if c := b.asked[i].command; !seenCmd[c] {
			seenCmd[c] = true
			commands = append(commands, c)
		}
		// An empty rule (a held command with no clean entry to suggest) is not
		// recorded: "always allow" would try to add it and the settings reject
		// an empty command.
		if r := b.asked[i].rule; r != "" && !seenRule[r] {
			seenRule[r] = true
			rules = append(rules, r)
		}
	}
	primary := b.asked[0]
	// The approval id is scoped to the attempt that raised it, as <attempt>-<id>
	// (ApprovalScope, the runner's turn -> attempt id). So the id already names
	// its one owner: control enforces the attempt prefix on a runner's writes and
	// reads (jobs), and no reader resolves by the bare local id, which makes a
	// runner naming another turn's approval — a cross-turn decision or a
	// duplicate id — impossible by construction. Without a scope (tests, or a
	// non-attempt context) the local id stands alone.
	id := "ap-" + b.g.run + "-" + strconv.FormatUint(b.g.seq.Add(1), 10)
	if b.g.approvalScope != nil {
		id = b.g.approvalScope(b.ex.turn, id)
	}
	b.holdID = id // the id a hold then waits on (hold.go)
	b.g.emit(b.ex, []event.Event{{Kind: event.ApprovalRequested, Approval: id, ToolID: primary.callID,
		ToolName: primary.name, Rule: primary.rule, Text: strings.Join(commands, "\n"),
		Commands: commands, Rules: rules}})
}

// passByteOrderMark hands on the byte order mark a reply can open with. The
// agent's client passes over it there and nowhere else, so the guard does
// the same: no event it reads after this has one passed over.
func (b *guardBody) passByteOrderMark() {
	const mark = adapter.ByteOrderMark
	for n := 1; n <= len(mark); n++ { // byte by byte, as firstByte reads
		if p, _ := b.br.Peek(n); string(p) != mark[:n] {
			return
		}
	}
	_, _ = b.br.Discard(len(mark))
	b.out.WriteString(mark)
}

// firstByte is the reply's first byte that is not white space, or 0.
func (b *guardBody) firstByte() byte {
	for n := 1; ; n++ {
		p, _ := b.br.Peek(n)
		if len(p) < n {
			return 0
		}
		if c := p[n-1]; c != ' ' && c != '\t' && c != '\r' && c != '\n' {
			return c
		}
	}
}

// maxFrame bounds one SSE frame, at the 64 MiB a whole reply is read up to
// (maxDecoded): a vendor line that never ends is cut at the bound
// instead of growing in memory for as long as the stream lasts (443).
const maxFrame = maxDecoded

// maxRetained bounds what the guard keeps of one reply: the frames it holds
// while a tool call is open, and the tool input it builds from their deltas.
// Each frame is bounded by maxFrame, but a block that opens and never closes
// would hold every frame after it, and grow with the stream's whole life
// (443). Past the bound the call fails and the held data is dropped.
const maxRetained = maxDecoded

// nextEvent gives the reply's next event, as bytes up to and including its
// blank line. readFrame cuts the stream at blank lines that end in LF; where
// some lines end in a bare CR, what it cut can hold several events, and the
// agent's client reads each. So each is given alone, and none passes unread.
// The error a frame was read with comes with its last event.
func (b *guardBody) nextEvent() ([]byte, error) {
	if len(b.rest) == 0 {
		b.rest, b.restErr = readFrame(b.br)
		if b.restErr == errTooLarge {
			f := b.rest
			b.rest = nil
			return f, errTooLarge
		}
	}
	var one []byte
	one, b.rest = adapter.CutStreamEvent(b.rest)
	if len(b.rest) > 0 {
		return one, nil
	}
	return one, b.restErr
}

// readFrame reads one SSE frame, up to and including its blank line. A frame
// past maxFrame is cut at the bound and returns errTooLarge.
func readFrame(br *bufio.Reader) ([]byte, error) {
	var f []byte
	start := 0 // where the current physical line begins in f
	for {
		line, err := br.ReadSlice('\n')
		f = append(f, line...)
		if len(f) > maxFrame {
			return f[:maxFrame], errTooLarge
		}
		if err == bufio.ErrBufferFull {
			// The line is longer than the buffer and has no newline yet.
			continue
		}
		if err != nil {
			return f, err
		}
		// Blankness is a property of the whole physical line, not of the last
		// chunk: a line whose content fills the buffer exactly ends in a chunk
		// that holds only its line feed.
		if len(bytes.TrimRight(f[start:], "\r\n")) == 0 {
			return f, nil
		}
		start = len(f)
	}
}

// frameData is the JSON of a frame's data lines, and the frame's event name.
func frameData(f []byte) (data []byte, ev string) {
	e := adapter.ReadStreamEvent(f)
	return e.Data, e.Name
}

func (b *guardBody) frame(f []byte) {
	data, _ := frameData(f)
	var d map[string]any
	_ = decodeJSON(data, &d) // a frame that is not JSON, such as [DONE], has no type
	typ, _ := d["type"].(string)
	// The reply's terminal event: only a reply that reaches it is complete, so
	// only then is an approval recorded (an early EOF after an error or a
	// partial stream is not a real ask).
	switch typ {
	case "message_stop", "response.completed", "response.incomplete":
		b.complete = true
	}
	if b.vendor == "anthropic" {
		idx := string(jsonText(d["index"]))
		switch typ {
		case "content_block_start":
			if cb, _ := d["content_block"].(map[string]any); cb["type"] == "tool_use" {
				name, _ := cb["name"].(string)
				id, _ := cb["id"].(string)
				oc := &openCall{name: name, id: id}
				if v, ok := cb["input"]; ok {
					oc.start = jsonText(v)
				}
				b.open[idx] = oc
			}
		case "content_block_delta":
			if c := b.open[idx]; c != nil {
				dl, _ := d["delta"].(map[string]any)
				s, _ := dl["partial_json"].(string)
				if !b.retain(len(s)) {
					return
				}
				c.input.WriteString(s)
			}
		case "content_block_stop":
			if c := b.open[idx]; c != nil {
				b.retained -= c.input.Len()
				delete(b.open, idx)
				b.decideCandidates(idx, c.id, c.name, b.anthropicCandidates(c.name, c))
			}
		}
	} else {
		switch typ {
		case "response.output_item.added":
			if it, _ := d["item"].(map[string]any); isCallItem(it["type"]) {
				id, _ := it["id"].(string)
				b.open[id] = &openCall{}
			}
		case "response.output_item.done":
			it, _ := d["item"].(map[string]any)
			id, _ := it["id"].(string)
			if b.open[id] != nil {
				delete(b.open, id)
				callID, _ := it["call_id"].(string)
				name, _ := it["name"].(string)
				b.decide(id, callID, name, inputOf(it), it)
			}
		}
	}
	if len(b.open) > 0 || len(b.held) > 0 || b.hold.state() == holdPending {
		if !b.retain(len(f)) {
			return
		}
		b.held = append(b.held, f)
		if len(b.open) == 0 {
			switch {
			case b.hold.state() == holdPending && !b.complete:
				// Keep buffering the rest of the reply, so one approval covers
				// every Ask call; the hold begins once the reply is complete.
			case b.hold.state() == holdPending:
				// Complete: the hold goes live (or refuses inline if nothing to
				// wait on). startHold moves the lifecycle off holdPending.
				b.startHold()
			default:
				b.flush()
			}
		}
		return
	}
	b.pass(f)
}

// retain counts n more bytes of the reply the guard is holding, and answers
// false when they pass maxRetained: the call ends with errTooLarge and every
// held frame and open tool input is dropped, so a block that never closes
// fails one call instead of growing until the gateway dies (443).
func (b *guardBody) retain(n int) bool {
	b.retained += n
	if b.retained <= maxRetained {
		return true
	}
	b.held = nil
	b.open = map[string]*openCall{}
	b.retained = 0
	b.err = errTooLarge
	return false
}

// inputOf is an OpenAI call item's input, as JSON, for the event.
func inputOf(it map[string]any) json.RawMessage {
	for _, k := range []string{"input", "arguments", "action"} {
		if v, ok := it[k]; ok {
			if s, ok := v.(string); ok && k == "arguments" {
				return json.RawMessage(s)
			}
			return jsonText(v)
		}
	}
	return nil
}

func jsonText(v any) []byte {
	b, _ := encodeJSON(v)
	return b
}

// decide refuses a finished call whose command a rule forbids or asks, and
// records the refusal as an event. A single call can run several commands (a
// codex exec script), so forbid is checked across every command first (forbid
// wins over ask), then ask across every command: an ask call is refused with a
// "waiting for a person" message, and each of its ask commands is collected for
// the reply's one approval (registerApproval).
// candidate is one input a finished tool call may be acting on, and the
// commands read from it. A streamed Anthropic call can carry more than one
// input (its content_block_start and its input_json_delta frames), and the
// client may run either.
type candidate struct {
	input json.RawMessage
	cmds  []string
}

// decide refuses a finished call whose command a rule forbids or asks: the
// single-input case (OpenAI's items, and an Anthropic call seen through one
// input), a thin wrapper over decideCandidates.
func (b *guardBody) decide(key, callID, name string, input json.RawMessage, item map[string]any) {
	b.decideCandidates(key, callID, name, []candidate{{input: input, cmds: commandsOf(b.vendor, item)}})
}

// anthropicCandidates are the inputs a finished streamed tool_use may be
// acting on: the one built from its input_json_delta frames and the one its
// content_block_start carried. A client may run either, so both are decided.
// The delta input is first, so it is the one shown on the card when a command
// is held. An empty or non-object input is left out.
func (b *guardBody) anthropicCandidates(name string, c *openCall) []candidate {
	var out []candidate
	add := func(in json.RawMessage) {
		var v any
		if len(bytes.TrimSpace(in)) == 0 || decodeJSON(in, &v) != nil {
			return
		}
		if _, ok := v.(map[string]any); !ok {
			return
		}
		out = append(out, candidate{input: in, cmds: commandsOf(b.vendor, map[string]any{"name": name, "input": v})})
	}
	add(json.RawMessage(c.input.String()))
	add(c.start)
	return out
}

// decideCandidates refuses a finished call whose command a rule forbids or
// asks, across every candidate input: forbid or ask on any of them governs, so
// the call is safe whichever input the client runs. Each distinct command is
// decided once; the input shown for its refusal or on its card is the first
// candidate that carried it. A single call can run several commands (a codex
// exec script), so forbid is checked across every command first (forbid wins
// over ask), then ask across every command: an ask call is refused with a
// "waiting for a person" message, and each of its ask commands is collected for
// the reply's one approval (registerApproval).
func (b *guardBody) decideCandidates(key, callID, name string, cands []candidate) {
	// A replaced tool, or a tool in a replaced mode, is refused before any
	// command of it is read: its replacement is the way, whatever the rules.
	inputs := make([]json.RawMessage, 0, len(cands))
	for _, c := range cands {
		inputs = append(inputs, c.input)
	}
	if r, in, ok := replacedCall(b.replaced, name, inputs); ok {
		b.refuse(key, callID, name, in, r.Rule(), replacedText(r))
		return
	}
	if !b.commands {
		return
	}
	type cmdInput struct {
		cmd   string
		input json.RawMessage
	}
	var cmds []cmdInput
	seen := map[string]bool{}
	for _, cand := range cands {
		for _, c := range cand.cmds {
			if seen[c] {
				continue
			}
			seen[c] = true
			cmds = append(cmds, cmdInput{cmd: c, input: cand.input})
		}
	}
	decs := make([]Decision, len(cmds))
	for i, c := range cmds {
		decs[i], _ = b.decideLine(c.cmd)
	}
	// Forbid wins over the whole call: any command refused refuses it, before
	// any ask of the same call is recorded.
	for i, c := range cmds {
		if decs[i] == Refuse {
			_, rule := b.decideLine(c.cmd)
			b.refuse(key, callID, name, c.input, rule, refusalText(rule))
			return
		}
	}
	// Then hold every command on ask, or unlisted under the ask default. The
	// entries an "always allow" moves to allow are the ask entries the command
	// matched (each checked alone, so a chain matching two collects both); for
	// the parts held only because they are unlisted, an entry is suggested from
	// that part itself (suggestRules), so "always allow" adds the command that
	// was held, not an earlier allowed part or a wrapper. A held command with no
	// clean rule (a run-time command) is still shown on the card with no rule;
	// "always allow" then adds nothing for it.
	var askCmds []string
	firstRule := ""
	var askInput json.RawMessage
	for i, c := range cmds {
		if decs[i] != Ask {
			continue
		}
		if askInput == nil {
			askInput = c.input
		}
		askCmds = append(askCmds, c.cmd)
		rules := append(b.matchedAsk(c.cmd), b.suggestRules(c.cmd)...)
		if len(rules) == 0 {
			b.asked = append(b.asked, heldCall{key: key, callID: callID, name: name, command: c.cmd, rule: ""})
			continue
		}
		for _, rule := range rules {
			b.asked = append(b.asked, heldCall{key: key, callID: callID, name: name, command: c.cmd, rule: rule})
			if firstRule == "" && rule != "" {
				firstRule = rule
			}
		}
	}
	if len(askCmds) > 0 {
		if b.streamed && b.g.decider != nil {
			// Streamed, and the gateway can ask control: hold the reply (H1).
			// The call is not refused yet — an allow lets it through unchanged,
			// a refuse or a timeout refuses it (startHold, holdStep). Remember
			// this call so the hold can refuse it then.
			b.hold.begin() // holdNone -> holdPending (idempotent across Ask calls)
			b.heldKeys = append(b.heldKeys, heldKey{key: key, callID: callID, name: name, input: askInput, rule: firstRule})
		} else {
			// Unstreamed, or no decider wired: refuse inline, as before H1.
			b.refuse(key, callID, name, askInput, firstRule, askRefusal(strings.Join(askCmds, "; ")))
		}
	}
}

// suggestRules proposes an allow entry for each part of line that is held only
// because it is on no list (an unlisted final command) or held only by a
// wildcard ask entry (suggestRule): its program and, when it has one, its
// subcommand, never wider than the guard reads. A wrapper (sudo, env), an allowed or asked part,
// and a part with no clean rule are skipped, so an "always allow" adds the
// command that was actually held — not an earlier allowed part or the wrapper.
//
// A line the parser cannot read, at any depth (a sh -c script inside it too),
// suggests nothing: it is decided as a command that is not known, so it is
// held, and no words of it are a command a person chose. Cut into runs of
// words, a stray quote turned code inside quotes into "import", "if
// isinstance" and the like (codex-cli 0.171.0, 2026-11-23, a live turn). Its
// card has no rule, so "always allow" adds nothing for it; "allow once"
// still runs it. Nor does a command whose name, or a word an ask entry
// compares, is known only at run time: no entry would allow it.
func (b *guardBody) suggestRules(line string) []string {
	if !parsedThrough(line) {
		return nil
	}
	var out []string
	eachCommand(line, 0, func(c command, soft bool) bool {
		if soft || c.probe || !c.nameExact() {
			return true // a wrapper, whose inner command governs; a probe; or no name to allow
		}
		if _, ok := firstMatch(b.rules.Allow, c, exactMatch); ok {
			return true
		}
		if _, ok := firstMatch(pinned(b.rules.Ask), c, couldMatch); ok {
			return true // an ask entry, collected by matchedAsk
		}
		if r := suggestRule(c); r != "" && !containsRule(out, r) {
			out = append(out, r)
		}
		return true
	})
	return out
}

// decideLine decides one command line. The turn's rules decide it; then, if it
// would be held and it exactly matches a command allowed once for this turn, it
// runs instead. Allow once softens a hold, never a refusal: a forbidden command
// is refused even if it was allowed once, so a forbid always wins.
func (b *guardBody) decideLine(line string) (Decision, string) {
	dec, rule := classify(b.rules, line)
	if dec == Ask {
		for _, a := range b.allowOnce {
			if a == line {
				return Allow, ""
			}
		}
	}
	return dec, rule
}

// matchedAsk is every ask entry a simple command of line matches, in order,
// without repeats: the entries an "always allow" moves from ask to allow. A
// wildcard is never one of them: a command it holds gets an entry of its own
// (suggestRules), and the wildcard stays in ask.
func (b *guardBody) matchedAsk(line string) []string {
	var out []string
	eachCommand(line, 0, func(c command, _ bool) bool {
		for _, r := range pinned(b.rules.Ask) {
			if exactMatch(strings.Fields(r), c) && !containsRule(out, r) {
				out = append(out, r)
			}
		}
		return true
	})
	return out
}

// pinned is a rules list without its wildcards and without its entries of
// git and only git's options (git --no-pager, gitOptionsOnly). Such an ask
// entry covers every git command, as a wildcard covers every command, so it
// is treated as one: an "always" on a command it holds adds that command's
// own entry (git push), which wins over it, and the entry stays in ask.
// Moving it to allow would allow nothing.
func pinned(list []string) []string {
	var out []string
	for _, r := range named(list) {
		if !gitOptionsOnly(strings.Fields(r)) {
			out = append(out, r)
		}
	}
	return out
}

// named is a rules list without its wildcards.
func named(list []string) []string {
	var out []string
	for _, r := range list {
		if !WildcardRule(r) {
			out = append(out, r)
		}
	}
	return out
}

func containsRule(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// refuse renames a call so the agent cannot run it and tells the model text in
// place of its output. rule names the matched entry (for the event); text is
// what the agent is told, kept so fixHistory and a local_shell_call's rewrite
// both use the right wording (forbid or ask).
func (b *guardBody) refuse(key, callID, name string, input json.RawMessage, rule, text string) {
	b.refused[key] = text
	if callID != "" {
		b.g.refused.add(callID, text)
	}
	in := input
	if !json.Valid(in) {
		in = nil
	}
	b.g.emit(b.ex, []event.Event{{Kind: event.ToolRefused, ToolID: callID, ToolName: name,
		ToolInput: in, Rule: rule, Text: text}})
}

// flush hands on every held frame, renamed where refused.
func (b *guardBody) flush() {
	for _, f := range b.held {
		b.retained -= len(f)
		b.pass(f)
	}
	b.held = nil
}

// pass writes a frame, renamed when it names a refused call.
func (b *guardBody) pass(f []byte) {
	if len(b.refused) > 0 {
		f = b.rename(f)
	}
	b.out.Write(f)
}

func (b *guardBody) rename(f []byte) []byte {
	data, ev := frameData(f)
	var d map[string]any
	if decodeJSON(data, &d) != nil {
		return f
	}
	changed := false
	ren := func(it map[string]any, key string) {
		if rule, ok := b.refused[key]; ok && refuseItem(it, rule) {
			changed = true
		}
	}
	item := func(v any) {
		if it, ok := v.(map[string]any); ok {
			id, _ := it["id"].(string)
			ren(it, id)
		}
	}
	switch d["type"] {
	case "content_block_start":
		if cb, ok := d["content_block"].(map[string]any); ok {
			ren(cb, string(jsonText(d["index"])))
		}
	case "response.output_item.added", "response.output_item.done":
		item(d["item"])
	case "response.completed", "response.incomplete", "response.done", "response.failed":
		resp, _ := d["response"].(map[string]any)
		outs, _ := resp["output"].([]any)
		for _, o := range outs {
			item(o)
		}
	}
	if !changed {
		return f
	}
	j, err := encodeJSON(d)
	if err != nil {
		return f
	}
	var s bytes.Buffer
	if ev != "" {
		s.WriteString("event: " + ev + "\n")
	}
	s.WriteString("data: ")
	s.Write(j)
	s.WriteString("\n\n")
	return s.Bytes()
}

// refuseItem makes a refused call one the agent cannot run as written, and
// says whether it changed it. A named call is renamed. A local_shell_call has
// no name, so its command becomes one that prints the refusal and fails.
func refuseItem(it map[string]any, text string) bool {
	if name, ok := it["name"].(string); ok {
		if strings.HasPrefix(name, RefusedPrefix) {
			return false
		}
		it["name"] = RefusedPrefix + name
		return true
	}
	if a, ok := it["action"].(map[string]any); ok && it["type"] == "local_shell_call" {
		// A local_shell_call has no name, so it becomes a command that prints the
		// refusal (forbid or ask, whichever matched) and fails.
		a["command"] = []any{"sh", "-c", `printf '%s\n' "$1" >&2; exit 1`, "sh", text}
		return true
	}
	return false
}

// rewriteJSON renames each refused call of an unstreamed reply: Anthropic's
// content, OpenAI's output.
// jsonCalls returns the vendor's reply items that are tool calls, by vendor.
func (b *guardBody) jsonCalls(all []byte) (m map[string]any, items []map[string]any, ids []string) {
	if decodeJSON(all, &m) != nil {
		return nil, nil, nil
	}
	key := "output"
	if b.vendor == "anthropic" {
		key = "content"
	}
	list, _ := m[key].([]any)
	for _, v := range list {
		it, ok := v.(map[string]any)
		if !ok {
			continue
		}
		var callID string
		switch {
		case b.vendor == "anthropic" && it["type"] == "tool_use":
			callID, _ = it["id"].(string)
		case b.vendor == "openai" && isCallItem(it["type"]):
			callID, _ = it["call_id"].(string)
		default:
			continue
		}
		items = append(items, it)
		ids = append(ids, callID)
	}
	return m, items, ids
}

// rewriteJSON decides each call of an unstreamed reply (forbid and ask refuse
// alike), then returns the reply with every refused call renamed so the agent
// gets the guard's refusal in its place. Unchanged when nothing is refused.
func (b *guardBody) rewriteJSON(all []byte) []byte {
	m, items, ids := b.jsonCalls(all)
	if m == nil {
		return all
	}
	for i, it := range items {
		name, _ := it["name"].(string)
		var input json.RawMessage
		if b.vendor == "anthropic" {
			input = jsonText(it["input"])
		} else {
			input = inputOf(it)
		}
		b.decide(ids[i], ids[i], name, input, it)
	}
	changed := false
	for i, it := range items {
		if rule, ok := b.refused[ids[i]]; ok && refuseItem(it, rule) {
			changed = true
		}
	}
	if !changed {
		return all
	}
	out, err := encodeJSON(m)
	if err != nil {
		return all
	}
	return out
}
