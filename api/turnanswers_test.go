package api

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
)

// A turn that answers twice shows both answers, in order with their times
// (0.6.7). Claude Code resumes after its own background command ends, so
// t_5794feb266e80f67 (2026-11-26) had two turn.completed, and GET
// /api/v0/turns/{id} showed only the last as reply: the first answer, a table
// for the person's decision, was out of sight. A call that ends on a tool
// gives no answer.
func TestTurnShowsEveryAnswer(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	t0 := time.Date(2026, 11, 26, 14, 56, 0, 0, time.UTC)
	ev := func(id string, kind event.Kind, at time.Duration, exchange, text string) event.Event {
		return event.Event{ID: id, Kind: kind, Time: t0.Add(at), Session: "s1", Turn: "t1", Exchange: exchange, Text: text}
	}
	appendAll(t, e.store,
		ev("e1", event.TurnStarted, 0, "", "decide"),
		ev("e2", event.ModelRequested, time.Second, "x1", ""),
		ev("e3", event.ModelResponded, 2*time.Second, "x1", "let me run it"), // ends on a tool: no answer
		ev("e4", event.ModelRequested, 3*time.Second, "x2", ""),
		ev("e5", event.ModelResponded, 49*time.Second, "x2", "| option | cost |"),
		ev("e6", event.TurnCompleted, 49*time.Second, "x2", ""),
		ev("e7", event.ModelRequested, 4*time.Minute, "x3", ""),
		ev("e8", event.ModelResponded, 4*time.Minute+56*time.Second, "x3", "the command finished"),
		ev("e9", event.TurnCompleted, 4*time.Minute+56*time.Second, "x3", ""),
	)
	var one OneTurn
	if code := getJSON(t, e, "/api/v0/turns/t1", &one); code != 200 {
		t.Fatalf("GET the turn: %d", code)
	}
	r := one.Turn.Replies
	if len(r) != 2 || r[0].Text != "| option | cost |" || !r[0].Time.Equal(t0.Add(49*time.Second)) ||
		r[1].Text != "the command finished" || !r[1].Time.Equal(t0.Add(4*time.Minute+56*time.Second)) {
		t.Fatalf("replies %+v, want both answers in order with their times", r)
	}
	if one.Turn.Reply != "the command finished" {
		t.Errorf("reply %q, want the last answer", one.Turn.Reply)
	}
	var only map[string]string
	if code := getJSON(t, e, "/api/v0/turns/t1/reply", &only); code != 200 || len(only) != 1 || only["reply"] != one.Turn.Reply {
		t.Errorf("GET reply: %d %v, want only the last answer", code, only)
	}
}

func TestTurnReplySession(t *testing.T) {
	t.Parallel()
	e := mcpEnv(t)
	now := time.Now().UTC()
	for _, s := range []string{"s1", "s2"} {
		appendAll(t, e.store,
			event.Event{ID: s + "a", Kind: event.TurnStarted, Session: s, Turn: "t1", Time: now},
			event.Event{ID: s + "b", Kind: event.ModelRequested, Session: s, Turn: "t1", Time: now, Exchange: s},
			event.Event{ID: s + "c", Kind: event.ModelResponded, Session: s, Turn: "t1", Time: now, Exchange: s, Text: s},
		)
	}
	const path = "/api/v0/turns/t1/reply"
	narrow := keyWith(t, e, token, "narrow", `"policy":{"forbid":[{"action":"getTurn","on":"Session::s2"}]}`)
	for _, q := range []string{"", "?session=s2"} {
		if code := direct(t, e, narrow.Key, "GET", path+q, ""); code != 403 {
			t.Errorf("GET %s: %d, want 403 for s2", path+q, code)
		}
	}
	code, raw := with(t, e, narrow.Key, "GET", path+"?session=s1", "")
	var got map[string]string
	if code != 200 || json.Unmarshal([]byte(raw), &got) != nil || got["reply"] != "s1" {
		t.Errorf("reply in s1: %d %s", code, raw)
	}
	if code := getJSON(t, e, path+"?session=other", nil); code != 404 {
		t.Errorf("missing turn: %d, want 404", code)
	}
}

func TestReadAPILongTurnReply(t *testing.T) {
	t.Parallel()
	e := mcpEnv(t)
	want := "a" + strings.Repeat("é", maxCallReply/2) + "\nend"
	now := time.Now().UTC()
	ev := func(id string, kind event.Kind, exchange, text string) event.Event {
		return event.Event{ID: id, Kind: kind, Time: now, Session: "s1", Turn: "t1", Exchange: exchange, Text: text}
	}
	side := ev("e5", event.ModelRequested, "x2", "")
	side.Side = true
	appendAll(t, e.store,
		ev("e1", event.TurnStarted, "", "prompt"),
		ev("e2", event.ModelRequested, "x1", ""),
		ev("e3", event.ModelResponded, "x1", want),
		ev("e4", event.TurnCompleted, "x1", ""),
		side, ev("e6", event.ModelResponded, "x2", "side reply"),
	)
	read := func(from int) string {
		_, v := rpc(t, e, mcpReadTok, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_api","arguments":{"path":"/api/v0/turns/t1/reply","from":`+strconv.Itoa(from)+`}}}`)
		return resultText(v)
	}
	first, note, _ := strings.Cut(read(0), "\n[part: ")
	if !strings.Contains(note, "from "+strconv.Itoa(len(first))+" for the next part") {
		t.Fatalf("no next part after %d bytes: %q", len(first), note)
	}
	last, _, _ := strings.Cut(read(len(first)), "\n[part: ")
	var got map[string]string
	if err := json.Unmarshal([]byte(first+last), &got); err != nil || len(got) != 1 || got["reply"] != want {
		t.Errorf("joined reply: %v, %d bytes, want the whole %d-byte answer alone", err, len(got["reply"]), len(want))
	}
}
