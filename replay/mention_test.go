package replay

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
)

// A prompt that names a file in the folder ("@path"): Claude Code 2.1.333
// puts the file's read in front of the prompt, and the read's first block,
// the Read call, in a user message of its own. Seen 2026-12-01 against a
// local listener; every CodeRabbit review comment names its file so. The
// person's message is then two user messages, then the system message:
//
//	[user: Read call] [user: Read result, context, prompt] [system] ...
//
// Synthetic, in that exact shape.

const (
	readCall   = `{"type":"text","text":"<system-reminder>\nCalled the Read tool with the following input: {\"file_path\":\"/f/a.go\"}\n</system-reminder>","cache_control":{"type":"ephemeral"}}`
	readResult = `{"type":"text","text":"<system-reminder>\nResult of calling the Read tool:\n1\tpackage a\n</system-reminder>\n"}`
)

// namedFile is a request in that layout: prompt, then the system message,
// then rest.
func namedFile(prompt, system string, rest ...string) string {
	msgs := []string{`{"role":"user","content":[` + readCall + `]}`,
		`{"role":"user","content":[` + readResult + `,` + reminder + `,{"type":"text","text":` + jsonQuote(prompt) + `}]}`,
		system}
	msgs = append(msgs, rest...)
	return `{"model":"claude-x","messages":[` + strings.Join(msgs, ",") + `],` + top +
		`,"safeguards":[{"type":"s","classifier_context":{"v":1,"classifier_facts":[]}}],"stream":true}`
}

// A replayed turn's first request in that layout is the main thread's first:
// the history goes in front, as for a prompt that names no file, and only the
// prompt follows it. Before 2026-12-01 it was refused as "a request came
// before the turn's main thread's first one", six times, and Claude Code
// exited 1.
func TestSpliceWhenThePromptNamesAFile(t *testing.T) {
	_, r := twoTurns(t)
	first := namedFile("which word?", `{"role":"system","content":[{"type":"text","text":"`+sys2+`","cache_control":`+bp1h+`}]}`)
	rw := r.Rewrite("s", "t2", []byte(first), allBetas)
	if rw.Refuse != nil || rw.Body == nil {
		t.Fatalf("refused or unchanged: %+v", rw.Events)
	}
	want := `[` + t1History + `,` + t1ReplyBP + `,` +
		`{"role":"user","content":"which word?"},` +
		`{"role":"system","content":[{"type":"text","text":"` + cut2 + `","cache_control":` + bp1h + `}]}]`
	if got := field2(t, rw.Body, "messages"); got != want {
		t.Errorf("messages\n got %s\nwant %s", got, want)
	}

	// Its tool loop: the turn's own messages after the system message go on
	// unchanged, and no breakpoint is added.
	call := `{"role":"assistant","content":[{"type":"tool_use","id":"toolu_2","name":"Bash","input":{},"caller":{"type":"direct"}}]}`
	result := `{"role":"user","content":[{"tool_use_id":"toolu_2","type":"tool_result","content":"x","is_error":false}]}`
	rw = r.Rewrite("s", "t2", []byte(namedFile("which word?", `{"role":"system","content":"`+sys2+`"}`, call, result)), allBetas)
	if rw.Refuse != nil || rw.Body == nil {
		t.Fatalf("tool loop refused or unchanged: %+v", rw.Events)
	}
	want = `[` + t1History + `,` + t1Reply + `,` +
		`{"role":"user","content":"which word?"},` +
		`{"role":"system","content":"` + cut2 + `"},` + call + `,` + result + `]`
	if got := field2(t, rw.Body, "messages"); got != want {
		t.Errorf("tool loop messages\n got %s\nwant %s", got, want)
	}
}

// A session's first turn in that layout is a fresh request, not a compaction:
// no history.compacted, and the next turn's history is its calls as stored,
// with the file's read where Claude Code put it.
func TestFirstTurnThatNamesAFileIsNotCompacted(t *testing.T) {
	src := newSource()
	src.addTurn("t1", "remember the word kiwi", "")
	r := New(src)
	t1 := namedFile("remember the word kiwi", `{"role":"system","content":"`+sys1+`"}`)
	for _, e := range r.Rewrite("s", "t1", []byte(t1), allBetas).Events {
		if e.Kind == event.HistoryCompacted {
			t.Fatal("a first turn whose prompt names a file was recorded as compacted")
		}
	}
	src.addCall(t, "t1", "x-1", t1, t1Reply, "end_turn")
	src.addTurn("t2", "which word?", "t1")
	rw := r.Rewrite("s", "t2", []byte(t2First("which word?")), allBetas)
	if rw.Refuse != nil || rw.Body == nil {
		t.Fatalf("refused or unchanged: %+v", rw.Events)
	}
	msgs := mustElements(t, field(rw.Body, "messages"))
	if len(msgs) < 4 || !strings.Contains(string(msgs[0]), "Called the Read tool") ||
		!strings.Contains(string(msgs[1]), "remember the word kiwi") || role(msgs[2]) != "system" {
		t.Fatalf("turn 1's messages are not the history's first:\n%s", field(rw.Body, "messages"))
	}
	if strings.Contains(string(rw.Body), "compacted its context") {
		t.Error("turn 2's history was built as after a compaction")
	}
	// The context turn 1 had in its second user message is found there, so
	// turn 2's is not put in again (review, 2026-12-01: it was put
	// in front of the Read call, and every later turn carried it twice).
	if n := strings.Count(string(rw.Body), "<system-reminder>ctx</system-reminder>"); n != 1 {
		t.Errorf("the context is in turn 2's request %d times, want once", n)
	}
	if n := strings.Count(string(rw.Body), "Called the Read tool"); n != 1 {
		t.Errorf("turn 1's file read is in turn 2's request %d times, want once", n)
	}
}

// What instructs the agent is found in the whole person's message, both its
// user messages, and goes in with no cache_control: the Read call's own
// breakpoint would take one of the request's four, and put an ephemeral one in
// front of the 1h ones. A history that holds none gets it with the new prompt,
// or at its head when it is over the budget. The file's read is not among it:
// it belongs to what the person said (standing.go).
func TestStandingContextFromAPersonsMessageInTwo(t *testing.T) {
	in, ok := claude{}.split([]byte(namedFile("which word?", `{"role":"system","content":"`+sys2+`"}`)))
	if !ok {
		t.Fatal("the request does not parse")
	}
	req := claude{}.parts(in, "which word?")
	now := instructions{items: claude{}.given(req.msgs, []opening{{at: req.at.at, n: req.at.n}})}
	const ctx = `{"type":"text","text":"<system-reminder>ctx</system-reminder>"}`
	if got := string(joinArray(now.items)); got != `[`+ctx+`]` {
		t.Fatalf("got %s\nwant [%s]", got, ctx)
	}
	src := newSource()
	src.addTurn("t1", "hi", "")
	h := &history{messages: []json.RawMessage{json.RawMessage(`{"role":"user","content":"hi"}`),
		json.RawMessage(`{"role":"assistant","content":[{"type":"text","text":"hello"}]}`)}}
	head := `{"role":"user","content":[` + ctx + `,{"type":"text","text":"hi"}]}`
	prompt := `{"type":"text","text":"which word?"}`
	for share, want := range map[float64][2]string{
		1:        {string(h.messages[0]), `{"role":"user","content":[` + ctx + `,` + prompt + `]}`},
		0.000001: {head, `{"role":"user","content":"which word?"}`},
	} {
		full, _, _, err := New(src).prepare("s", "t1", h, now, "claude-x", share)
		if err != nil {
			t.Fatal(err)
		}
		full.sent = new(sentHistory)
		out, _, err := claude{}.build(claude{}.parts(in, "which word?"), full, "which word?")
		if err != nil {
			t.Fatal(err)
		}
		msgs := mustElements(t, field(out, "messages"))
		if string(msgs[0]) != want[0] || string(msgs[2]) != want[1] {
			t.Errorf("budget %v: the history opens with %s\nand the prompt's message is %s\nwant %s\nand %s", share, msgs[0], msgs[2], want[0], want[1])
		}
	}
}
