package anthropic

import (
	"math"
	"testing"

	"github.com/staysup/agentbus/cost"
	"github.com/staysup/agentbus/event"
)

// On-demand compaction (compact-2026-09-04): the documented reply has
// top-level 0/0 and the whole billed call in a "compaction" iteration.
func TestCompactionIterationIsCounted(t *testing.T) {
	body := `{"id":"msg_01","type":"message","role":"assistant","model":"claude-opus-5-5",` +
		`"content":[{"type":"compaction","content":"Summary of the conversation...","signature":"EuYB"}],` +
		`"stop_reason":"compaction",` +
		`"usage":{"input_tokens":0,"output_tokens":0,"service_tier":"standard","inference_geo":"global",` +
		`"iterations":[{"type":"compaction","input_tokens":180000,"output_tokens":3500}]}}`
	evs, err := Adapter{}.ResponseEvents(200, "application/json", []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	e := evs[0]
	e.Vendor = "anthropic"
	r := cost.Default().Event(e)
	// 180,000 x $4/MTok + 3,500 x $20/MTok on claude-opus-5-5.
	const billed = 0.72 + 0.07
	if e.Usage.InputTokens != 180000 || e.Usage.OutputTokens != 3500 {
		t.Errorf("usage = %d in / %d out, want 180000 / 3500 (the compaction iteration)",
			e.Usage.InputTokens, e.Usage.OutputTokens)
	}
	if !r.Complete || math.Abs(r.USD-billed) > 1e-9 {
		t.Errorf("cost = $%.4f complete=%v missing=%v, want $%.4f complete=true", r.USD, r.Complete, r.Missing, billed)
	}
	// No message pass: the call ended with no prompt, not the 180,000 it read.
	wantContext(t, e.Usage, 0)
}

func wantContext(t *testing.T, u *event.Usage, want int) {
	t.Helper()
	if u.ContextTokens == nil || *u.ContextTokens != want {
		t.Errorf("context_tokens = %v, want %d", u.ContextTokens, want)
	}
}

// Threshold compaction without streaming: billing sums the passes, context is
// the final message pass.
func TestCompactionThresholdContextIsFinalMessage(t *testing.T) {
	body := `{"id":"msg_02","type":"message","role":"assistant","model":"claude-opus-5-5",` +
		`"content":[{"type":"text","text":"done"}],"stop_reason":"end_turn",` +
		`"usage":{"input_tokens":23000,"output_tokens":1000,` +
		`"iterations":[{"type":"compaction","input_tokens":180000,"output_tokens":3500},` +
		`{"type":"message","input_tokens":3000,"cache_read_input_tokens":15000,"cache_creation_input_tokens":5000,"output_tokens":1000}]}}`
	evs, err := Adapter{}.ResponseEvents(200, "application/json", []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	u := evs[0].Usage
	if u.InputTokens != 183000 || u.CacheReadTokens != 15000 || u.CacheWriteTokens != 5000 || u.OutputTokens != 4500 {
		t.Errorf("usage = %+v, want summed 183000/15000/5000/4500", u)
	}
	wantContext(t, u, 23000)
}

// An ordinary reply has no iterations: context_tokens stays nil.
func TestNoIterationsLeavesContextNil(t *testing.T) {
	body := `{"id":"m","type":"message","role":"assistant","model":"claude-opus-5-5",` +
		`"content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn",` +
		`"usage":{"input_tokens":10,"output_tokens":2}}`
	evs, err := Adapter{}.ResponseEvents(200, "application/json", []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if evs[0].Usage.ContextTokens != nil {
		t.Errorf("context_tokens = %d, want nil", *evs[0].Usage.ContextTokens)
	}
}

// Threshold compaction (compact_20260112) in a stream: the top-level counts
// in message_delta are the message iteration only; the compaction pass that
// read the 180,000-token history is in iterations.
func TestStreamedCompactionIterationIsCounted(t *testing.T) {
	body := "event: message_start\n" +
		`data: {"type":"message_start","message":{"model":"claude-opus-5-5","role":"assistant","content":[],"usage":{"input_tokens":23000,"output_tokens":1,"service_tier":"standard","inference_geo":"global"}}}` + "\n\n" +
		"event: content_block_start\n" + `data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n\n" +
		"event: content_block_delta\n" + `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"done"}}` + "\n\n" +
		"event: content_block_stop\n" + `data: {"type":"content_block_stop","index":0}` + "\n\n" +
		"event: message_delta\n" +
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":23000,"output_tokens":1000,` +
		`"iterations":[{"type":"compaction","input_tokens":180000,"output_tokens":3500},{"type":"message","input_tokens":23000,"output_tokens":1000}]}}` + "\n\n" +
		"event: message_stop\n" + `data: {"type":"message_stop"}` + "\n\n"
	evs, err := Adapter{}.ResponseEvents(200, "text/event-stream", []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	e := evs[0]
	e.Vendor = "anthropic"
	r := cost.Default().Event(e)
	// (180,000 + 23,000) x $4/MTok + (3,500 + 1,000) x $20/MTok.
	const billed = 0.812 + 0.09
	if e.Usage.InputTokens != 203000 || e.Usage.OutputTokens != 4500 {
		t.Errorf("usage = %d in / %d out, want 203000 / 4500 (sum of iterations)",
			e.Usage.InputTokens, e.Usage.OutputTokens)
	}
	if !r.Complete || math.Abs(r.USD-billed) > 1e-9 {
		t.Errorf("cost = $%.4f complete=%v missing=%v, want $%.4f complete=true", r.USD, r.Complete, r.Missing, billed)
	}
	wantContext(t, e.Usage, 23000)
}

func TestIterationsCacheTokensAndNoDoubleCount(t *testing.T) {
	t.Run("cache tokens summed across iterations", func(t *testing.T) {
		body := stream(
			`{"type":"message_start","message":{"model":"claude-opus-5-5","role":"assistant","content":[],"usage":{"input_tokens":10,"output_tokens":1,"cache_read_input_tokens":500,"cache_creation_input_tokens":200,"cache_creation":{"ephemeral_5m_input_tokens":200,"ephemeral_1h_input_tokens":0},"service_tier":"standard","inference_geo":"global"}}}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":10,"output_tokens":50,"cache_read_input_tokens":500,"cache_creation_input_tokens":200,"cache_creation":{"ephemeral_5m_input_tokens":200,"ephemeral_1h_input_tokens":0},"iterations":[`+
				`{"type":"compaction","input_tokens":1000,"output_tokens":300,"cache_read_input_tokens":4000,"cache_creation_input_tokens":500,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":500}},`+
				`{"type":"message","input_tokens":10,"output_tokens":50,"cache_read_input_tokens":500,"cache_creation_input_tokens":200,"cache_creation":{"ephemeral_5m_input_tokens":200,"ephemeral_1h_input_tokens":0}}]}}`,
			`{"type":"message_stop"}`)
		evs := respond(t, "text/event-stream", body)
		u := evs[0].Usage
		if u.InputTokens != 1010 || u.OutputTokens != 350 || u.CacheReadTokens != 4500 ||
			u.CacheWriteTokens != 700 || u.CacheWrite5mTokens != 200 || u.CacheWrite1hTokens != 500 {
			t.Fatalf("unexpected summed usage: %+v", *u)
		}
		e := evs[0]
		e.Vendor = "anthropic"
		r := cost.Default().Event(e)
		if !r.Complete {
			t.Fatalf("expected complete cost, missing=%v", r.Missing)
		}
	})

	t.Run("empty iterations falls back to top-level without double counting", func(t *testing.T) {
		body := `{"model":"claude-opus-5-5","role":"assistant","content":[],"stop_reason":"end_turn",` +
			`"usage":{"input_tokens":100,"output_tokens":20,"cache_read_input_tokens":300,"service_tier":"standard","inference_geo":"global","iterations":[]}}`
		evs := respond(t, "application/json", body)
		u := evs[0].Usage
		if u.InputTokens != 100 || u.OutputTokens != 20 || u.CacheReadTokens != 300 {
			t.Fatalf("unexpected usage: %+v", *u)
		}
	})

	t.Run("single message iteration not double counted", func(t *testing.T) {
		body := `{"model":"claude-opus-5-5","role":"assistant","content":[],"stop_reason":"end_turn",` +
			`"usage":{"input_tokens":100,"output_tokens":20,"service_tier":"standard","inference_geo":"global",` +
			`"iterations":[{"type":"message","input_tokens":100,"output_tokens":20}]}}`
		evs := respond(t, "application/json", body)
		u := evs[0].Usage
		if u.InputTokens != 100 || u.OutputTokens != 20 {
			t.Fatalf("unexpected usage: %+v", *u)
		}
	})
}

func TestUnknownIterationTypeLeavesCostIncomplete(t *testing.T) {
	body := `{"model":"claude-opus-5-5","role":"assistant","content":[],"stop_reason":"end_turn",` +
		`"usage":{"input_tokens":100,"output_tokens":20,"service_tier":"standard","inference_geo":"global",` +
		`"iterations":[{"type":"message","input_tokens":100,"output_tokens":20},{"type":"advisor","input_tokens":500,"output_tokens":50,"extra_iter_field":1}]}}`
	evs := respond(t, "application/json", body)
	e := evs[0]
	e.Vendor = "anthropic"
	r := cost.Default().Event(e)
	if r.Complete {
		t.Fatalf("expected incomplete cost for unknown iteration type, got complete ($%.4f)", r.USD)
	}
	if !e.Usage.CostPartial {
		t.Fatalf("expected CostPartial=true on usage")
	}
	wantUnexpected(t, evs,
		event.Unexpected{Where: "usage.iterations[]", Field: "extra_iter_field"},
		event.Unexpected{Where: "usage.iterations[].type", Value: "advisor"})
}
