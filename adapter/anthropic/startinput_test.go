package anthropic

import "testing"

// A tool_use whose whole input is in content_block_start and whose only
// input_json_delta is empty keeps that input in the record, so the record
// agrees with what the gateway guard read from it. It recorded {} before.
func TestBuildKeepsStartInputWhenDeltaEmpty(t *testing.T) {
	stream := sse(
		`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"rm -rf x"}}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":""}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_stop"}`,
	)
	msg, _, err := Adapter{}.Build(200, "text/event-stream", stream)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"rm -rf x"}}]}`
	if string(msg) != want {
		t.Errorf("got  %s\nwant %s", msg, want)
	}
}
