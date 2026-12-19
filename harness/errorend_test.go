package harness

import "testing"

// Each harness's error end, in the exact shape it printed (each line's
// source is next to its harness's ErrorEnd), reads why; the lines a normal
// end or a retry prints read nothing.
func TestErrorEnd(t *testing.T) {
	for _, c := range []struct {
		harness, line, want string
	}{
		// claude 2.1.333, 2026-12-07, an endpoint that refused it (cut to
		// the fields that matter; key order as printed).
		{"claude", `{"duration_api_ms":0,"stop_reason":"stop_sequence","session_id":"61f68158-eab5-46b8-ae9c-3417fb19b695","total_cost_usd":0,"terminal_reason":"api_error","is_error":true,"num_turns":1,"subtype":"success","api_error_status":null,"api_error":"connection_failed","result":"API Error: Connection refused — a firewall or proxy may be blocking it (ECONNREFUSED)","type":"result","duration_ms":181954}`,
			"API Error: Connection refused — a firewall or proxy may be blocking it (ECONNREFUSED)"},
		// The 0.6.12 first run: a Claude login that expired.
		{"claude", `{"type":"result","subtype":"success","is_error":true,"result":"Failed to authenticate: OAuth token has expired. Run ` + "`claude auth login`" + `","session_id":"61f68158-eab5-46b8-ae9c-3417fb19b695"}`,
			"Failed to authenticate: OAuth token has expired. Run `claude auth login`"},
		{"claude", `{"type":"result","subtype":"success","is_error":false,"result":"done","session_id":"61f68158-eab5-46b8-ae9c-3417fb19b695"}`, ""},
		// codex-cli 0.164.0, 2026-12-07, a 401 from its endpoint.
		{"codex", `{"type":"turn.failed","error":{"message":"unexpected status 401 Unauthorized: Your authentication token has expired. Please sign in again., url: http://127.0.0.1:47409/v1/responses"}}`,
			"unexpected status 401 Unauthorized: Your authentication token has expired. Please sign in again., url: http://127.0.0.1:47409/v1/responses"},
		{"codex", `{"type":"error","message":"Reconnecting... waiting for network (Connection failed: error sending request)"}`, ""},
		{"codex", `{"type":"thread.started","thread_id":"01a25203-3dc5-7620-918f-e69d4bec0caa"}`, ""},
		// agy 1.6.0, 2026-12-17, no login.
		{"agy", `{"event":"result","result":{"conversation_id":"","status":"ERROR","response":"","error":"authentication failed or timed out","duration_seconds":0,"num_turns":0,"usage":{"input_tokens":0,"output_tokens":0,"thinking_tokens":0,"cache_read_tokens":0,"total_tokens":0},"finished_reason":"error"}}`,
			"authentication failed or timed out"},
		{"agy", `{"event":"result","result":{"conversation_id":"c1","status":"SUCCESS","response":"done","error":""}}`, ""},
		// opencode 2.1.1, 2026-12-07, a 401 from its provider.
		{"opencode", `{"type":"error","timestamp":1796672377114,"sessionID":"ses_dadfb2feeffevaq2rU1nWLYWB2","error":{"type":"provider.auth","message":"Your authentication token has expired. Please sign in again.","status":401,"response":{"body":"{}"}}}`,
			"Your authentication token has expired. Please sign in again."},
		{"opencode", `{"type":"step_start","timestamp":1796672377113,"sessionID":"ses_dadfb2feeffevaq2rU1nWLYWB2","part":{"type":"step-start"}}`, ""},
		// Not JSON, or the field of another type: nothing.
		{"claude", `Error: not json`, ""},
		{"codex", `{"type":"turn.failed","error":{"message":42}}`, ""},
		{"agy", `{"event":"result","result":{"status":"ERROR","error":"   "}}`, ""},
	} {
		h, _ := Get(c.harness)
		end := h.Info().ErrorEnd
		if end == nil {
			t.Fatalf("%s has no ErrorEnd", c.harness)
		}
		got, ok := end.Read([]byte(c.line))
		if got != c.want || ok != (c.want != "") {
			t.Errorf("%s %.60s: %q %v, want %q", c.harness, c.line, got, ok, c.want)
		}
	}
	if sh, _ := Get("shell"); sh.Info().ErrorEnd != nil {
		t.Error("the shell writes no error end")
	}
}
