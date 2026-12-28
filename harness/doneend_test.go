package harness

import "testing"

// Each harness's end of its turn, in the exact shape it was seen in, and
// lines that are not it.
func TestDoneEndRead(t *testing.T) {
	claude, _ := Get("claude")
	codex, _ := Get("codex")
	for _, tc := range []struct {
		name string
		h    Harness
		line string
		want bool
	}{
		{"claude result", claude, `{"type":"result","subtype":"success","is_error":false,"result":"done","session_id":"0b8e0b4e-0000-4000-8000-000000000000"}`, true},
		{"claude error result", claude, `{"type":"result","is_error":true,"result":"API Error: Connection refused"}`, true},
		{"claude other line", claude, `{"type":"system","subtype":"init"}`, false},
		{"claude not JSON", claude, `result`, false},
		{"codex turn.completed", codex, `{"type":"turn.completed","usage":{"input_tokens":10}}`, true},
		{"codex turn.failed", codex, `{"type":"turn.failed","error":{"message":"unauthorized"}}`, true},
		{"codex thread.started", codex, `{"type":"thread.started","thread_id":"t"}`, false},
	} {
		if got := tc.h.Info().DoneEnd.Read([]byte(tc.line)); got != tc.want {
			t.Errorf("%s: Read %t, want %t", tc.name, got, tc.want)
		}
	}
	// A turn Claude Code answered itself says so (2.1.x, 2026-12-28, /cost);
	// one that called the model, or does not count, does not.
	for line, want := range map[string]bool{
		`{"type":"result","num_turns":0,"duration_api_ms":0,"local_command":"cost","result":"Current session: 9% used"}`: true,
		`{"type":"result","num_turns":1,"duration_api_ms":808,"result":"noted"}`:                                         false,
		`{"type":"result","num_turns":0,"duration_api_ms":808,"result":"noted"}`:                                         false,
		`{"type":"result","result":"done"}`:                                                                              false,
	} {
		if got := claude.Info().NoCallEnd.Read([]byte(line)); got != want {
			t.Errorf("NoCallEnd %s: %t, want %t", line, got, want)
		}
	}
	// A harness with none never matches, and an empty shape matches nothing.
	if (DoneEnd(nil)).Read([]byte(`{"type":"result"}`)) || (DoneEnd{{}}).Read([]byte(`{}`)) {
		t.Error("an empty DoneEnd matched a line")
	}
}
