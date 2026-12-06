package anthropic

import (
	"testing"

	"github.com/staysup/agentbus/cost"
	"github.com/staysup/agentbus/event"
)

func TestCompactionIterationCacheCounts(t *testing.T) {
	body := `{"model":"claude-opus-5-5","usage":{"input_tokens":35,"output_tokens":15,"cache_read_input_tokens":130,"cache_creation_input_tokens":30,"iterations":[` +
		`{"type":"message","input_tokens":30,"output_tokens":5,"cache_read_input_tokens":100,"cache_creation_input_tokens":20,"cache_creation":{"ephemeral_5m_input_tokens":20}},` +
		`{"type":"compaction","input_tokens":1000,"output_tokens":40,"cache_read_input_tokens":300,"cache_creation_input_tokens":40,"cache_creation":{"ephemeral_1h_input_tokens":40}},` +
		`{"type":"message","input_tokens":5,"output_tokens":10,"cache_read_input_tokens":30,"cache_creation_input_tokens":10,"cache_creation":{"ephemeral_5m_input_tokens":10}}]}}`
	u := respond(t, "application/json", body)[0].Usage
	if u.InputTokens != 1035 || u.OutputTokens != 55 || u.CacheReadTokens != 430 ||
		u.CacheWriteTokens != 70 || u.CacheWrite5mTokens != 30 || u.CacheWrite1hTokens != 40 {
		t.Errorf("unexpected billed token counts: %+v", *u)
	}
	if u.ContextTokens == nil {
		t.Fatal("context tokens were omitted")
	}
	if got := *u.ContextTokens; got != 45 {
		t.Errorf("context tokens = %d, want 45 from the final message pass", got)
	}
}

func TestUnknownIterationLeavesCostIncomplete(t *testing.T) {
	body := `{"model":"claude-opus-5-5","usage":{"service_tier":"standard","iterations":[` +
		`{"type":"message","input_tokens":100,"output_tokens":20},` +
		`{"type":"other_pass","input_tokens":500,"output_tokens":50}]}}`
	evs := respond(t, "application/json", body)
	reply := evs[0]
	reply.Vendor = "anthropic"
	got := cost.Default().Event(reply)
	if got.Complete || got.USD <= 0 {
		t.Errorf("cost = %+v, want a positive partial cost", got)
	}
	wantUnexpected(t, evs, event.Unexpected{Where: "usage.iterations[].type", Value: "other_pass"})
}
