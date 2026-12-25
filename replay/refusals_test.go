package replay

import (
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
)

// refusalCase is one API format's requests of a turn whose prompt is "one",
// with a tool result of any text.
type refusalCase struct {
	name         string
	replayer     func(Source) *Replayer
	conversation string
	// head is the request up to its prompt, p; step one tool call with id
	// and its result, out; tail the rest of the body.
	head func(p string) string
	step func(id, out string) string
	tail string
}

func refusalCases() []refusalCase {
	return []refusalCase{
		{name: "anthropic", replayer: New, conversation: "messages",
			head: func(p string) string {
				return `{"model":"claude-x","messages":[{"role":"user","content":[{"type":"text","text":"<system-reminder>r</system-reminder>"},{"type":"text","text":` + jsonQuote(p) + `}]},` +
					`{"role":"system","content":[{"type":"text","text":"# Environment\nenv\n\nToday's date is d.","cache_control":{"type":"ephemeral"}}]}`
			},
			step: func(id, out string) string {
				return `,{"role":"assistant","content":[{"type":"tool_use","id":"` + id + `","name":"Bash","input":{"command":"x"}}]}` +
					`,{"role":"user","content":[{"type":"tool_result","tool_use_id":"` + id + `","content":` + jsonQuote(out) + `,"is_error":true}]}`
			},
			tail: `],"tools":[{"name":"Bash","input_schema":{}}],"stream":true}`},
		{name: "openai-responses", replayer: NewCodex, conversation: "input",
			head: func(p string) string {
				return `{"model":"gpt-x","stream":true,"store":false,"prompt_cache_key":"th1","tools":[{"type":"function","name":"exec","parameters":{"type":"object"}}],"input":[` +
					`{"type":"message","role":"developer","content":[{"type":"input_text","text":"base"}],"internal_chat_message_metadata_passthrough":{"content_item_kinds":["model.base_instructions"]}},` +
					`{"type":"message","role":"user","content":[{"type":"input_text","text":` + jsonQuote(p) + `}],"internal_chat_message_metadata_passthrough":{"content_item_kinds":["user.text"]}}`
			},
			step: func(id, out string) string {
				return `,{"type":"reasoning","summary":[],"encrypted_content":"RQ=="},{"type":"function_call","call_id":"` + id + `","name":"exec","arguments":"{}"},{"type":"function_call_output","call_id":"` + id + `","output":` + jsonQuote(out) + `}`
			},
			tail: `]}`},
		{name: "chat-completions", replayer: NewChatCompletions, conversation: "messages",
			head: func(p string) string {
				return `{"model":"z-ai/glm-5.3-flash","messages":[{"role":"system","content":"You are opencode."},{"role":"user","content":` + jsonQuote(p) + `}`
			},
			step: func(id, out string) string {
				return `,{"role":"assistant","content":null,"tool_calls":[{"id":"` + id + `","type":"function","function":{"name":"bash","arguments":"{}"}}]}` +
					`,{"role":"tool","tool_call_id":"` + id + `","content":` + jsonQuote(out) + `}`
			},
			tail: `],"tools":[{"type":"function","function":{"name":"bash","parameters":{"type":"object"}}}],"stream":true}`},
	}
}

// The three refusals seen on 2026-12-15, as the agent read them, and the
// Linux wall's word for a write outside the copy.
var refusalOutputs = []struct{ name, out string }{
	{"tmp write", "/bin/sh: /tmp/gate.95226: Operation not permitted"},
	{"ps", "zsh: operation not permitted: ps"},
	{"ps by execvp", "execvp() of '/bin/ps' failed: Operation not permitted"},
	{"write outside the copy", "touch: /Users/me/project/a.txt: Operation not permitted"},
	{"write outside the copy on Linux", "touch: cannot touch '/home/me/project/a.txt': Read-only file system"},
}

const wallHintText = "the wall's hint: write in $TMPDIR"

// sendRefusal sends req as a call of turn t1 and answers its conversation as
// the vendor gets it.
func sendRefusal(t *testing.T, r *Replayer, c refusalCase, req string) []string {
	t.Helper()
	rw := r.Rewrite("s", "t1", []byte(req), allBetas)
	if rw.Refuse != nil {
		t.Fatalf("refused: %+v", rw.Events)
	}
	if rw.Body == nil {
		return conversationOf(t, []byte(req), c.conversation)
	}
	return conversationOf(t, rw.Body, c.conversation)
}

func newRefusalTurn(c refusalCase) (*Replayer, *fakeNotes) {
	src := newSource()
	src.addTurn("t1", "one", "")
	r := c.replayer(src)
	notes := &fakeNotes{hint: wallHintText}
	r.SetNotes(notes)
	return r, notes
}

// A refusal of the system in the tool result the agent read since it last
// spoke brings the turn's hint on that same call, at the end, where a note
// goes, for every API format and each refusal seen. The turn's runner is told
// once for it, and a later call whose new tool result holds no refusal does
// not tell it again.
func TestRefusalReadBringsTheHint(t *testing.T) {
	for _, c := range refusalCases() {
		for _, o := range refusalOutputs {
			t.Run(c.name+"/"+o.name, func(t *testing.T) {
				r, notes := newRefusalTurn(c)
				if got := sendRefusal(t, r, c, c.head("one")+c.tail); notes.refused != 0 || strings.Contains(strings.Join(got, ""), wallHintText) {
					t.Fatalf("the first call, with no refusal, told the runner %d times or carried the hint", notes.refused)
				}
				req := c.head("one") + c.step("k1", o.out) + c.tail
				before := conversationOf(t, []byte(req), c.conversation)
				got := sendRefusal(t, r, c, req)
				if notes.refused != 1 {
					t.Fatalf("the runner was told %d times, want once", notes.refused)
				}
				if len(got) != len(before)+1 || !strings.Contains(got[len(got)-1], wallHintText) {
					t.Fatalf("the call does not end with the hint:\n%s", strings.Join(got, "\n"))
				}
				eqConversation(t, "the agent's own messages", got[:len(before)], before)
				sendRefusal(t, r, c, c.head("one")+c.step("k1", o.out)+c.step("k2", "a.go")+c.tail)
				if notes.refused != 1 {
					t.Errorf("a call with no new refusal told the runner again: %d", notes.refused)
				}
			})
		}
	}
}

// What the agent read before it last spoke is not read again: a refusal in an
// earlier tool result, or in a note AgentBus put in an earlier call, tells the
// runner nothing. A tool result with no refusal tells it nothing either, and
// the call goes as the harness sent it.
func TestOnlyANewRefusalBringsTheHint(t *testing.T) {
	for _, c := range refusalCases() {
		t.Run(c.name, func(t *testing.T) {
			r, notes := newRefusalTurn(c)
			sendRefusal(t, r, c, c.head("one")+c.tail)
			plain := c.head("one") + c.step("k1", "a.go") + c.tail
			if got := sendRefusal(t, r, c, plain); notes.refused != 0 || strings.Join(got, "\n") != strings.Join(conversationOf(t, []byte(plain), c.conversation), "\n") {
				t.Fatalf("a plain tool result told the runner %d times, or the call changed", notes.refused)
			}
			sendRefusal(t, r, c, c.head("one")+c.step("k1", refusalOutputs[0].out)+c.step("k2", "a.go")+c.tail)
			if notes.refused != 0 {
				t.Errorf("a refusal read before the model last spoke told the runner %d times", notes.refused)
			}
		})
	}
}

// A refusal in a note the call takes, a command's result sent to the session
// while the turn ran, brings the hint on the same call, after that note.
func TestRefusalInANoteBringsTheHint(t *testing.T) {
	result := event.NoteMark + " with a message from AgentBus, not from the person.\n\n" +
		"Command: sh gate.sh\nExit code: 1\n\nIts output:\n\n> /bin/sh: /tmp/gate.95226: Operation not permitted\n"
	for _, c := range refusalCases() {
		t.Run(c.name, func(t *testing.T) {
			r, notes := newRefusalTurn(c)
			sendRefusal(t, r, c, c.head("one")+c.tail)
			notes.waiting = []event.Added{{Kind: event.AddedNote, Bytes: len(result), Text: result, Note: 7}}
			req := c.head("one") + c.step("k1", "a.go") + c.tail
			n := len(conversationOf(t, []byte(req), c.conversation))
			got := sendRefusal(t, r, c, req)
			if notes.refused != 1 || len(got) != n+2 || !strings.Contains(got[n], "gate.95226") || !strings.Contains(got[n+1], wallHintText) {
				t.Fatalf("told %d times; the call ends:\n%s", notes.refused, strings.Join(got[min(n, len(got)):], "\n"))
			}
		})
	}
}

// A delivered result as the turn's prompt is what the agent read before it
// first speaks: a refusal in it brings the hint on the turn's first call.
func TestRefusalInThePromptBringsTheHint(t *testing.T) {
	prompt := "[AgentBus] This message is from AgentBus, not from the person: the command you asked AgentBus to run has ended.\n\n" +
		"Its output:\n\n> /bin/sh: /tmp/gate.95226: Operation not permitted"
	for _, c := range refusalCases() {
		t.Run(c.name, func(t *testing.T) {
			src := newSource()
			src.addTurn("t1", prompt, "")
			r := c.replayer(src)
			notes := &fakeNotes{hint: wallHintText}
			r.SetNotes(notes)
			rw := r.Rewrite("s", "t1", []byte(c.head(prompt)+c.tail), allBetas)
			if rw.Refuse != nil || rw.Body == nil {
				t.Fatalf("the first call was refused or not changed: %+v", rw.Events)
			}
			if notes.refused != 1 || !strings.Contains(string(rw.Body), wallHintText) {
				t.Fatalf("told %d times; the call: %s", notes.refused, rw.Body)
			}
		})
	}
}
