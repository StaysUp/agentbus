//go:build integration

package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestXProcReplayAfterUnbuiltReply(t *testing.T) {
	// The stream has a stop reason and ends normally, but its tool input is
	// not JSON, and its stop is tool_use, so the gateway cannot rebuild it
	// (a cut by max_tokens is rebuilt since #278).
	const cut = `event: message_start
data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-x","content":[],"usage":{"input_tokens":10,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_cut","name":"Bash","input":{}}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"command\": \"echo"}}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":5}}

event: message_stop
data: {"type":"message_stop"}

`
	const first, next = "remember this prompt", "continue after the cut reply"
	followup := make(chan string, 1)
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		if strings.Contains(string(b), next) {
			select {
			case followup <- string(b):
			default:
			}
		} else if strings.Contains(string(b), first) {
			io.WriteString(w, cut)
			return
		}
		io.WriteString(w, streamedReply)
	}))
	t.Cleanup(vendor.Close)

	x := startServerUpstream(t, vendor.URL, "claude")
	x.setAgentEnv("ABTEST_FAKE_BODY=" + xFresh())
	x.addRunner("far", t.TempDir())
	fs := x.folders()
	session := x.runTurns(fs[0].Ref, fs[0].Machine, first, next)
	if hasKind(x.recordKinds(session), "replay.failed") {
		t.Fatal("the session recorded a replay failure")
	}
	select {
	case b := <-followup:
		if !strings.Contains(b, first) || !strings.Contains(b, "its last reply could not be read back") {
			t.Errorf("the next request lacks the earlier prompt or recovery note: %s", b)
		}
		if strings.Contains(b, "toolu_cut") {
			t.Errorf("the next request contains the unreconstructed tool call: %s", b)
		}
	default:
		t.Fatal("the vendor never received the next request")
	}
}
