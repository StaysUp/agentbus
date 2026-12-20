package replay

// A refusal the agent read (item 8g of the 0.7.0 queue, his rule 2026-12-15).
// When a turn's wall refuses something, the program that tried prints the
// system's own words ("Operation not permitted"), and AgentBus cannot reword
// them. What AgentBus does see is the agent's next request: what the agent
// read since it last spoke, its tool results, or a delivered result as its
// prompt. When those hold the system's refusal words, the turn's runner is
// told (Notes.Refused), and gives the turn its wall's note (run/wallhint.go),
// by the one note path (notes.go), on that same call.
//
// The words say when; the wall's own report says what. The report holds
// only writes, only on macOS, and a write only a moment after it was
// refused, while a refused ps (macOS will not start a setuid program in a
// wall) is no write at all. So the note names the refusal when the report
// holds it, and is the general one when it does not. A match is a help,
// never a guard: a refusal that is not the wall's brings a note too, and one
// whose program printed other words brings none. The runner gives each kind
// of note once a turn, so a match costs one note at most, and a turn three.
//
// A harness own replay does not serve (agy today) gets no hint: its turn's
// instructions still say where scratch files go (run.WallScratchLine).

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
)

// refusalWords are the system's words for a refusal, lower case: EPERM, which
// macOS's wall gives (Seatbelt), and EROFS, which Linux's gives for a path
// bound read-only (bubblewrap). EACCES ("Permission denied") is left out: a
// file's own mode gives it everywhere, wall or not.
var refusalWords = [][]byte{[]byte("operation not permitted"), []byte("read-only file system")}

// hasRefusalWords says text holds one of the system's refusal words, in any
// case: zsh prints "operation not permitted", sh "Operation not permitted".
func hasRefusalWords(text []byte) bool {
	low := bytes.ToLower(text)
	for _, w := range refusalWords {
		if bytes.Contains(low, w) {
			return true
		}
	}
	return false
}

// readRefusal says the agent read a refusal since it last spoke: a message of
// msgs after the last one the model wrote (format.fromModel) holds the
// system's refusal words. A request that opens with no model message is read
// whole: its prompt, a delivered command's result among them.
func readRefusal(f format, msgs []json.RawMessage) bool {
	for i := len(msgs) - 1; i >= 0 && !f.fromModel(msgs[i]); i-- {
		if hasRefusalWords(msgs[i]) {
			return true
		}
	}
	return false
}

// notesRefusal says one of notes holds the system's refusal words: a
// command's result sent to the session while the turn ran.
func notesRefusal(notes []event.Added) bool {
	for _, n := range notes {
		if hasRefusalWords([]byte(n.Text)) {
			return true
		}
	}
	return false
}

// fromModel: Anthropic Messages, the assistant's messages.
func (claude) fromModel(m json.RawMessage) bool { return role(m) == "assistant" }

// fromModel: OpenAI Responses, the assistant's messages and the items the
// model makes, its reasoning and its tool calls (function_call,
// custom_tool_call, local_shell_call and the like), never their outputs.
func (codex) fromModel(m json.RawMessage) bool {
	if role(m) == "assistant" {
		return true
	}
	t := body.Label(m, "type")
	return t == "reasoning" || strings.HasSuffix(t, "_call")
}

// fromModel: Chat Completions, the assistant's messages.
func (chatCompletions) fromModel(m json.RawMessage) bool { return role(m) == "assistant" }
