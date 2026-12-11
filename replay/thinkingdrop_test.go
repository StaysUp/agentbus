package replay

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// staleThinking and each format's withoutThinking, one message at a time.

// assistantOf is an assistant message of the blocks.
func assistantOf(blocks ...string) json.RawMessage {
	return json.RawMessage(`{"role":"assistant","content":[` + strings.Join(blocks, ",") + `]}`)
}

// userText is a user message of one text block.
func userText(text string) json.RawMessage {
	return json.RawMessage(`{"role":"user","content":[` + said(text) + `]}`)
}

// An assistant message loses its thinking blocks and nothing else; a message
// with nothing left says so.
func TestClaudeWithoutThinking(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   json.RawMessage
		want string // "" when the message goes
	}{
		{"thinking and a call", assistantOf(think(1, ""), toolUse(1, "ls")), string(assistantOf(toolUse(1, "ls")))},
		{"redacted_thinking and text", assistantOf(redacted(1, ""), said("hi")), string(assistantOf(said("hi")))},
		{"a run, text, a run", assistantOf(think(1, "a"), think(1, "b"), said("x"), redacted(1, "c")), string(assistantOf(said("x")))},
		{"thinking only", assistantOf(think(1, "")), ""},
		{"no thinking is as it was", assistantOf(said("x"), toolUse(1, "ls")), string(assistantOf(said("x"), toolUse(1, "ls")))},
		{"a string content is as it was", json.RawMessage(`{"role":"assistant","content":"hi"}`), `{"role":"assistant","content":"hi"}`},
		{"a user message is as it was", userText("thinking"), string(userText("thinking"))},
		{"a block that only mentions thinking", assistantOf(said(`{"type":"thinking"}`)), string(assistantOf(said(`{"type":"thinking"}`)))},
		{"fields besides content stay", json.RawMessage(`{"role":"assistant","x":1,"content":[` + think(1, "") + `,` + said("y") + `]}`), `{"role":"assistant","x":1,"content":[` + said("y") + `]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := claude{}.withoutThinking(tc.in)
			if (tc.want != "") != ok || string(got) != tc.want && ok {
				t.Errorf("got %s (kept %v), want %q", got, ok, tc.want)
			}
		})
	}
}

// A step, a restored context or a reference made text changes a message of
// the history; the thinking of every message from there on goes, and what is
// before stays.
func TestStaleThinking(t *testing.T) {
	a := assistantOf(think(1, ""), toolUse(1, "ls"))
	res := json.RawMessage(`{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"out"}]}`)
	stub := json.RawMessage(`{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"stub"}]}`)
	b := assistantOf(think(2, ""), said("done"))
	only := assistantOf(think(3, ""))
	note := (claude{}).note(thinkingLeftOut)
	seen := []json.RawMessage{userText("p1"), a, res, b, userText("p2"), only, userText("p3")}
	for _, tc := range []struct {
		name string
		now  []json.RawMessage
		want []json.RawMessage
	}{
		{"nothing changed", seen, seen},
		{"the last message changed", []json.RawMessage{seen[0], a, res, b, seen[4], only, userText("p3 changed")},
			[]json.RawMessage{seen[0], a, res, b, seen[4], only, userText("p3 changed")}},
		{"a result changed", []json.RawMessage{seen[0], a, stub, b, seen[4], only, seen[6]},
			[]json.RawMessage{seen[0], a, stub, assistantOf(said("done")), seen[4], note, seen[6]}},
		{"an assistant message changed", []json.RawMessage{seen[0], assistantOf(think(1, ""), toolUse(1, "stub")), res, b, seen[4], only, seen[6]},
			[]json.RawMessage{seen[0], assistantOf(toolUse(1, "stub")), res, assistantOf(said("done")), seen[4], note, seen[6]}},
		{"the first message changed", append([]json.RawMessage{userText("summary")}, seen[1:]...),
			[]json.RawMessage{userText("summary"), assistantOf(toolUse(1, "ls")), res, assistantOf(said("done")), seen[4], note, seen[6]}},
		{"messages left out", []json.RawMessage{seen[0], seen[4], only, seen[6]},
			[]json.RawMessage{seen[0], seen[4], note, seen[6]}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := joinArray(tc.now)
			got := staleThinking(claude{}, seen, tc.now)
			if string(joinArray(got)) != string(joinArray(tc.want)) {
				t.Errorf("\n got %s\nwant %s", joinArray(got), joinArray(tc.want))
			}
			if !bytes.Equal(before, joinArray(tc.now)) {
				t.Error("the messages were changed")
			}
		})
	}
}
