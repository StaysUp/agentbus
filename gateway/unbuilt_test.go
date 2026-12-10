package gateway

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/body"
)

// replies is a ReplyKeeper that records what it is handed.
type replies struct {
	mu  sync.Mutex
	got map[string]body.Reply
}

func (r *replies) KeepReply(rep body.Reply) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got[rep.Exchange] = rep
	return nil
}

type panicBuild struct{}

func (panicBuild) Build(int, string, []byte) (json.RawMessage, string, error) { panic("adapter bug") }

// cutToolInput is a Claude stream that reads whole (a message_delta with a
// stop, message_stop) but whose tool input is not JSON, with stop tool_use,
// so the reply cannot be rebuilt. A cut by max_tokens is rebuilt since #278;
// any other stop still refuses such an input (adapter/anthropic, 2026-12-09).
var cutToolInput = strings.Join([]string{
	`event: message_start`,
	`data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-x","content":[],"usage":{"input_tokens":10,"output_tokens":1}}}`,
	``,
	`event: content_block_start`,
	`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"Write","input":{}}}`,
	``,
	`event: content_block_delta`,
	`data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"file_path\": \"/tmp/a\", \"content\": \"abc"}}`,
	``,
	`event: message_delta`,
	`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":5}}`,
	``,
	`event: message_stop`,
	`data: {"type":"message_stop"}`,
	``,
}, "\n")

// A 200 reply its adapter cannot rebuild, or panics on, is kept as
// body.Unbuilt, so a reader knows it will never come; one that is not a 200
// keeps nothing, as before.
func TestUnbuiltReplyIsKept(t *testing.T) {
	keep := &replies{got: map[string]body.Reply{}}
	q := newBodyQueue(emptySplit{}, body.KeeperFunc(func(body.Call) error { return nil }), 1<<20, 64)
	q.build, q.keepReply = anthropic.Adapter{}, keep
	q.push(pendingBody{exchange: "x-cut", reply: true, status: 200, contentType: "text/event-stream", data: []byte(cutToolInput)})
	q.push(pendingBody{exchange: "x-500", reply: true, status: 500, contentType: "application/json", data: []byte(`{"type":"error"}`)})
	q.close()

	q2 := newBodyQueue(emptySplit{}, body.KeeperFunc(func(body.Call) error { return nil }), 1<<20, 64)
	q2.build, q2.keepReply = panicBuild{}, keep
	q2.push(pendingBody{exchange: "x-panic", reply: true, status: 200, contentType: "application/json", data: []byte(`{}`)})
	q2.close()

	for _, x := range []string{"x-cut", "x-panic"} {
		rep, ok := keep.got[x]
		if !ok || !rep.Unbuilt() || rep.Status != 200 || rep.Stop != "" {
			t.Errorf("%s: kept %+v %v, want body.Unbuilt", x, rep, ok)
		}
	}
	if rep, ok := keep.got["x-500"]; ok {
		t.Errorf("a 500 kept a reply: %+v", rep)
	}
}
