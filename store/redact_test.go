package store

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/redact"
)

// Every credential here is made up. Each case names the review finding it
// answers: r1 and r2 are the two Codex rounds, cr CodeRabbit.

// appendOne appends e to a new store and returns what was stored.
func appendOne(t *testing.T, e event.Event) string {
	t.Helper()
	s := newStore(t)
	e.ID, e.Time = "e1", time.Now()
	if _, _, err := s.Append(e); err != nil {
		t.Fatalf("append: %v", err)
	}
	recs, err := s.After(0, Filter{}, 10)
	if err != nil || len(recs) != 1 {
		t.Fatal(recs, err)
	}
	if !json.Valid(recs[0].Data) {
		t.Fatalf("stored invalid JSON: %s", recs[0].Data)
	}
	return string(recs[0].Data)
}

// r1#1: a credential AgentBus handled is hidden in the fields left out of
// the guess by shape too: tool output, the reply, a command's and the shell
// turn's output, a program's data.
func TestKnownHiddenInConversation(t *testing.T) {
	const key = "FAKEconversation0123456789abcdef"
	redact.Known.Remember(key)
	got := appendOne(t, event.Event{Kind: event.ToolCompleted, Session: "s1", Turn: "t1",
		ToolOutput: "Error: Incorrect API key provided: " + key, Text: "you sent " + key, Output: key,
		Data:    json.RawMessage(`{"error":"refused ` + key + `"}`),
		Command: &event.Command{ID: "c1", Line: "echo " + key, Output: key}})
	if strings.Contains(got, "FAKEconversation") || strings.Count(got, "[hidden]") != 6 {
		t.Fatalf("stored %s", got)
	}
}

// r2#4: a value written with a JSON escape (F for F) is found.
func TestKnownHiddenWhenEscaped(t *testing.T) {
	redact.Known.Remember("FAKEescaped0123456789")
	got := appendOne(t, event.Event{Kind: "x.p.e", Session: "s1",
		Data: json.RawMessage(`{"text":"FAKEescaped0123456789"}`)})
	if strings.Contains(got, "AKEescaped") {
		t.Fatalf("stored %s", got)
	}
	// A kept request piece is stored as its bytes, not encoded again.
	s := newStore(t)
	if err := s.KeepCall(call("x-esc", `{"role":"user","content":"\u0046AKEescaped0123456789"}`)); err != nil {
		t.Fatal(err)
	}
	cc, _, err := s.CallContext("x-esc", true)
	if b, _ := json.Marshal(cc); err != nil || strings.Contains(string(b), "AKEescaped") {
		t.Fatalf("kept %s %v", b, err)
	}
}

// r2#5: a value used as a key of a program's data is hidden.
func TestKnownHiddenInDataKeys(t *testing.T) {
	redact.Known.Remember("FAKEaskey0123456789")
	got := appendOne(t, event.Event{Kind: "x.p.e", Session: "s1",
		Data: json.RawMessage(`{"FAKEaskey0123456789":true}`)})
	if strings.Contains(got, "FAKEaskey") {
		t.Fatalf("stored %s", got)
	}
}

// r2#8: values remembered later do not push out an earlier one while the
// set is within its byte bound.
func TestKnownNotForgottenByCount(t *testing.T) {
	redact.Known.Remember("FAKEearliest0123456789")
	for i := range 5000 {
		redact.Known.Remember("FAKElater" + strconv.Itoa(1000000+i) + "abcdef")
	}
	got := appendOne(t, event.Event{Kind: event.ToolCompleted, Session: "s1", ToolOutput: "FAKEearliest0123456789"})
	if strings.Contains(got, "FAKEearliest") {
		t.Fatalf("stored %s", got)
	}
}

// r2#10: the exact value is hidden before a shape rule could cut it in two.
func TestKnownBeforeShapes(t *testing.T) {
	redact.Known.Remember("sk-FAKEabcdef01234567.FAKEsuffix4567")
	got := appendOne(t, event.Event{Kind: event.ModelResponded, Session: "s1",
		Error: "refused sk-FAKEabcdef01234567.FAKEsuffix4567"})
	if strings.Contains(got, "FAKEsuffix") || !strings.Contains(got, `"error":"refused [hidden]"`) {
		t.Fatalf("stored %s", got)
	}
}

// r2#12: a value is never matched across a JSON escape, which would leave
// invalid JSON and refuse the event.
func TestKnownNotAcrossEscapes(t *testing.T) {
	redact.Known.Remember("nFAKEacrossEscape0123")
	got := appendOne(t, event.Event{Kind: "x.p.e", Session: "s1",
		Data: json.RawMessage(`{"text":"\nFAKEacrossEscape0123"}`)})
	if !strings.Contains(got, `\nFAKEacrossEscape0123`) {
		t.Fatalf("stored %s", got)
	}
}

// r2#13: a value remembered by mistake never changes AgentBus's own fields:
// plain words such as an event kind are not remembered, and an own field's
// value (an id) is never matched, though the same text elsewhere is.
func TestKnownNeverChangesOwnFields(t *testing.T) {
	redact.Known.Remember("approval.requested", "t_0123456789abcdef01")
	got := appendOne(t, event.Event{Kind: event.ApprovalRequested, Session: "s1", Turn: "t_0123456789abcdef01",
		Text: "approval.requested by t_0123456789abcdef01"})
	if !strings.Contains(got, `"kind":"approval.requested"`) || !strings.Contains(got, `"turn":"t_0123456789abcdef01"`) ||
		!strings.Contains(got, `"text":"approval.requested by [hidden]"`) {
		t.Fatalf("stored %s", got)
	}
}

// cr (round 2), changed 2026-12-21: a known value that is a number in a
// program's data is hidden as the string "[hidden]" (an all-digit cookie a
// tool echoes is a credential too), and the JSON stays valid and the event
// stored. Another number, and AgentBus's own (seq), stay numbers.
func TestKnownNumbersHiddenValid(t *testing.T) {
	redact.Known.Remember("1234567890123456e7")
	got := appendOne(t, event.Event{Kind: "x.p.e", Session: "s1", Data: json.RawMessage(`{"cost":1234567890123456e7,"n":42}`)})
	if !strings.Contains(got, `"seq":1,`) || !strings.Contains(got, `{"cost":"[hidden]","n":42}`) || !json.Valid([]byte(got)) {
		t.Fatalf("stored %s", got)
	}
}

// r2#6, and kept bodies: a credential AgentBus handled is hidden in a kept
// request and reply, in their strings, keys, top fields, a piece's label and
// the reply's stop word.
func TestKeptBodiesHideKnown(t *testing.T) {
	const key = "FAKEkeptBody0123456789abcdef"
	redact.Known.Remember(key)
	s := newStore(t)
	c := call("x-1", `{"role":"user","content":[{"type":"tool_result","content":"printed `+key+`"}]}`,
		`{"`+key+`":1}`)
	c.Pieces[1].Label = key
	c.Top = json.RawMessage(`{"model":"m","metadata":{"user_id":"` + key + `"}}`)
	if err := s.KeepCall(c); err != nil {
		t.Fatal(err)
	}
	if err := s.KeepReply(body.Reply{Exchange: "x-1", Status: 200, Stop: key, Time: time.Now(),
		Message: json.RawMessage(`{"role":"assistant","content":"you sent ` + key + `"}`)}); err != nil {
		t.Fatal(err)
	}
	cc, found, err := s.CallContext("x-1", true)
	if err != nil || !found {
		t.Fatal(found, err)
	}
	r, found, err := s.Reply("x-1")
	if err != nil || !found {
		t.Fatal(found, err)
	}
	all, _ := json.Marshal([]any{cc, r})
	if strings.Contains(string(all), "FAKEkeptBody") {
		t.Fatalf("kept %s", all)
	}
	for _, p := range cc.Pieces {
		if !json.Valid(p.JSON) {
			t.Fatalf("kept invalid JSON %s", p.JSON)
		}
	}
}

// The event handed back is the one stored, and the caller's is unchanged.
func TestAppendHandsBackWhatIsStored(t *testing.T) {
	const key = "FAKEhandedBack0123456789"
	redact.Known.Remember(key)
	s := newStore(t)
	in := event.Event{ID: "e1", Kind: event.ToolCompleted, Time: time.Now(), Session: "s1", ToolOutput: key}
	out, _, err := s.Append(in)
	if err != nil || in.ToolOutput != key || out.ToolOutput != "[hidden]" {
		t.Fatalf("in %q out %q %v", in.ToolOutput, out.ToolOutput, err)
	}
}
