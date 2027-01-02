package store

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
)

// keepOnce keeps calls of session s1, one turn, each with the pieces given
// as JSON messages, the replies given by exchange, and each call's events.
func keepOnce(t *testing.T, s *Store, calls [][]string, replies map[string]string) {
	t.Helper()
	now := time.Unix(1793858039, 0).UTC()
	for i, msgs := range calls {
		x := "x-" + string(rune('1'+i))
		var pieces []body.Piece
		for _, m := range msgs {
			pieces = append(pieces, body.Piece{Kind: body.Message, Label: body.Label(json.RawMessage(m), "role"), JSON: json.RawMessage(m)})
		}
		if err := s.KeepCall(body.Call{Exchange: x, Session: "s1", Vendor: "anthropic", Time: now.Add(time.Duration(i) * time.Second),
			Request: body.Request{Top: json.RawMessage(`{"model":"m"}`), Pieces: pieces}}); err != nil {
			t.Fatal(err)
		}
		if r, ok := replies[x]; ok {
			if err := s.KeepReply(body.Reply{Exchange: x, Status: 200, Stop: "end_turn", Time: now, Message: json.RawMessage(r)}); err != nil {
				t.Fatal(err)
			}
		}
		for _, k := range []event.Kind{event.ModelRequested, event.ModelResponded} {
			if _, _, err := s.Append(event.Event{ID: "evt_" + x + string(k), Time: now, Kind: k, Session: "s1", Turn: "t_1", Exchange: x}); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func hitsOf(t *testing.T, s *Store, q string) string {
	t.Helper()
	var got []string
	for _, h := range search(t, s, SearchQuery{Q: q}).Hits {
		got = append(got, where(h))
	}
	return strings.Join(got, " ")
}

// Claude Code puts its cache breakpoint on the last message of each request,
// so a message carries cache_control in the call where it is last and none in
// every later call, a tool_result's too, on its block and on the blocks
// inside it. The message is still searched once, in the first call that
// carried it, and its hit reads the bytes that call sent.
func TestSearchFindsAMessageOnceWhereverItsBreakpointIs(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	bp := `"cache_control":{"type":"ephemeral"}`
	userLast := `{"role":"user","content":[{"type":"text","text":"find the needle",` + bp + `}]}`
	user := `{"role":"user","content":[{"type":"text","text":"find the needle"}]}`
	asst := `{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"/a/x.go"}}]}`
	resultLast := `{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":[{"type":"text","text":"package haystack",` + bp + `}],` + bp + `}]}`
	result := `{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":[{"type":"text","text":"package haystack"}]}]}`
	asst2 := `{"role":"assistant","content":[{"type":"text","text":"done"}]}`
	next := `{"role":"user","content":[{"type":"text","text":"thanks",` + bp + `}]}`
	keepOnce(t, s, [][]string{{userLast}, {user, asst, resultLast}, {user, asst, result, asst2, next}}, nil)
	if got := hitsOf(t, s, "needle"); got != "request:x-1/0" {
		t.Errorf("needle: hits %q, want only request:x-1/0", got)
	}
	if got := hitsOf(t, s, "haystack"); got != "request:x-2/2" {
		t.Errorf("haystack: hits %q, want only request:x-2/2", got)
	}
	res := search(t, s, SearchQuery{Q: "needle"})
	if len(res.Hits) == 1 && res.Hits[0].Read != "/api/v0/turns/t_1/calls/x-1/pieces/0" {
		t.Errorf("read path %q, want x-1's own piece", res.Hits[0].Read)
	}
}

// A kept reply comes back in the next turn's first request with a cache
// breakpoint on its last block: a resumed Claude Code puts one there, and own
// replay copies it (breakpointOnLast; replay's TestSpliceFirstRequestListContent
// has the bytes). In the calls after, it comes back as kept. It is searched
// once, as the reply. 2026-12-31: a 40-turn Claude Code 2.1.358 session had 79
// hits for a word only its 40 replies held.
func TestSearchFindsAReplyOnceWhenItComesBackWithABreakpoint(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "events.db"))
	bp := `"cache_control":{"type":"ephemeral","ttl":"1h"}`
	user1 := `{"role":"user","content":"name an animal"}`
	reply := `{"role":"assistant","content":[{"type":"thinking","thinking":"","signature":"U0lH"},{"type":"text","text":"A zebracorn."}]}`
	replyBP := `{"role":"assistant","content":[{"type":"thinking","thinking":"","signature":"U0lH"},{"type":"text","text":"A zebracorn.",` + bp + `}]}`
	user2 := `{"role":"user","content":"another"}`
	user3 := `{"role":"user","content":[{"type":"text","text":"one more",` + bp + `}]}`
	reply2 := `{"role":"assistant","content":[{"type":"text","text":"A zebracorn again."}]}`
	keepOnce(t, s, [][]string{{user1}, {user1, replyBP, user2}, {user1, reply, user2, reply2, user3}},
		map[string]string{"x-1": reply, "x-2": reply2})
	if got := hitsOf(t, s, "zebracorn"); got != "reply:x-2 reply:x-1" {
		t.Errorf("hits %q, want each reply once: reply:x-2 reply:x-1", got)
	}
}

// uncached takes cache_control out of content blocks and the blocks inside a
// tool_result, and nothing else: a tool's input is the application's data.
// What is left keeps its bytes, and a piece with none is its own bytes.
func TestUncachedTakesOutOnlyTheBreakpoints(t *testing.T) {
	bp := `"cache_control":{"type":"ephemeral"}`
	for _, c := range []struct{ in, want string }{
		{`{"role":"user","content":[{"type":"text","text":"hi",` + bp + `}]}`, `{"role":"user","content":[{"type":"text","text":"hi"}]}`},
		{`{"role":"user","content":[{"tool_use_id":"t","type":"tool_result","content":[{"type":"text","text":"out",` + bp + `}],"is_error":false,` + bp + `}]}`,
			`{"role":"user","content":[{"tool_use_id":"t","type":"tool_result","content":[{"type":"text","text":"out"}],"is_error":false}]}`},
		{`{"role":"assistant","content":[{"type":"tool_use","id":"t","name":"Bash","input":{"command":"echo",` + bp + `}}]}`, ""},
		{`{"role":"user","content":"a string with \"cache_control\" in it"}`, ""},
		{`{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}`, ""},
	} {
		want := c.want
		if want == "" {
			want = c.in
		}
		out, changed := uncached([]byte(c.in))
		if string(out) != want || changed != (c.want != "") {
			t.Errorf("uncached(%s)\n got %s, %v\nwant %s", c.in, out, changed, want)
		}
	}
}
