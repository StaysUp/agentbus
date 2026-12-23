package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/url"
	"strings"
	"testing"

	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/event"
)

// streamGuard builds the guard of a streamed Anthropic reply, so a test feeds
// it frames one by one, as the reply arrives.
func streamGuard(t *testing.T, rules Rules) *guardBody {
	t.Helper()
	g := New(&url.URL{}, anthropic.Adapter{}, &event.Memory{})
	return g.guardReply(context.Background(), &exchange{id: "x1", session: "s1", turn: "t_1"},
		rules, nil, io.NopCloser(strings.NewReader("")), func(error) {}).(*guardBody)
}

// toolUse feeds one streamed tool_use block at index 1: its
// content_block_start with start as its input, an input_json_delta for each of
// deltas, then its content_block_stop.
func toolUse(t *testing.T, b *guardBody, name string, start any, deltas ...string) {
	t.Helper()
	frame := func(v map[string]any) {
		j, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		b.frame([]byte("event: " + v["type"].(string) + "\ndata: " + string(j) + "\n\n"))
	}
	frame(map[string]any{"type": "content_block_start", "index": 1,
		"content_block": map[string]any{"type": "tool_use", "id": "toolu_1", "name": name, "input": start}})
	for _, d := range deltas {
		frame(map[string]any{"type": "content_block_delta", "index": 1,
			"delta": map[string]any{"type": "input_json_delta", "partial_json": d}})
	}
	frame(map[string]any{"type": "content_block_stop", "index": 1})
}

// A streamed tool_use may carry its input in its input_json_delta frames, whole
// in its content_block_start, or in both. The command guard decides every
// input present, so a forbidden command is refused whichever one the client
// runs; a command no rule names still runs. adapter/anthropic's Build keeps a
// start input the same way (TestBuildKeepsStartInputWhenDeltaEmpty).
func TestStreamedCommandInputInBlockStart(t *testing.T) {
	forbid := Rules{Unlisted: Allow, Forbid: []string{"rm"}}
	rm := map[string]any{"command": "rm -rf build"}
	whole, _ := json.Marshal(rm)

	// In deltas (the control).
	b := streamGuard(t, forbid)
	toolUse(t, b, "Bash", map[string]any{}, string(whole))
	if _, ok := b.refused["1"]; !ok {
		t.Error("a forbidden command in deltas was not refused")
	}
	// Whole in content_block_start, no delta.
	b = streamGuard(t, forbid)
	toolUse(t, b, "Bash", rm)
	if _, ok := b.refused["1"]; !ok {
		t.Error("a forbidden command in content_block_start was not refused")
	}
	// In content_block_start, with an empty {} delta: both inputs decided.
	b = streamGuard(t, forbid)
	toolUse(t, b, "Bash", rm, "{}")
	if _, ok := b.refused["1"]; !ok {
		t.Error("a forbidden command in content_block_start with an empty delta was not refused")
	}
	// A forbidden content_block_start and a benign delta: both decided, refused.
	b = streamGuard(t, forbid)
	toolUse(t, b, "Bash", rm, `{"command":"ls"}`)
	if _, ok := b.refused["1"]; !ok {
		t.Error("a forbidden content_block_start with a benign delta was not refused")
	}
	// A command no rule names runs.
	b = streamGuard(t, forbid)
	toolUse(t, b, "Bash", map[string]any{"command": "ls build"})
	if _, ok := b.refused["1"]; ok {
		t.Error("a command no rule names was refused")
	}
}
