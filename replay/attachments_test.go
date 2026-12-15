package replay

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

func openReplayStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestReplayWithAttachmentsAllFormats(t *testing.T) {
	now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	att := []event.Attachment{{
		ID: "att_01", SHA256: strings.Repeat("a", 64), MediaType: "image/png", Name: "shot.png", Size: 16,
	}}

	t.Run("claude preserves image blocks and ignores trailing Image source marker", func(t *testing.T) {
		st := openReplayStore(t)
		// Turn 1: text turn with kept call + reply.
		if _, _, err := st.Append(event.Event{ID: "e1", Kind: event.TurnStarted, Session: "s1", Turn: "t1", Time: now, Text: "first"}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.Append(event.Event{ID: "e2", Kind: event.ModelRequested, Session: "s1", Turn: "t1", Exchange: "ex1", Time: now}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.Append(event.Event{ID: "e3", Kind: event.ModelResponded, Session: "s1", Turn: "t1", Exchange: "ex1", Time: now, Status: 200, StopReason: "end_turn"}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.Append(event.Event{ID: "e4", Kind: event.TurnCompleted, Session: "s1", Turn: "t1", Time: now}); err != nil {
			t.Fatal(err)
		}
		if err := st.KeepCall(body.Call{
			Exchange: "ex1", Session: "s1", Vendor: "anthropic", Time: now,
			Top: json.RawMessage(`{"model":"claude-sonnet"}`),
			Pieces: []body.Piece{
				{Kind: body.Tool, Label: "Bash", JSON: json.RawMessage(`{"name":"Bash","type":"function"}`)},
				{Kind: body.System, JSON: json.RawMessage(`{"type":"text","text":"sys"}`)},
				{Kind: body.Message, Label: "user", JSON: json.RawMessage(`{"role":"user","content":[{"type":"text","text":"first"}]}`)},
				{Kind: body.Message, Label: "system", JSON: json.RawMessage(`{"role":"system","content":[{"type":"text","text":"<env>cwd</env>"}]}`)},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if err := st.KeepReply(body.Reply{
			Exchange: "ex1",
			Message:  json.RawMessage(`{"role":"assistant","content":[{"type":"text","text":"ok"}]}`),
			Status:   200, Stop: "end_turn", Time: now,
		}); err != nil {
			t.Fatal(err)
		}

		// Turn 2: image-only turn (Text == "", Attachments non-empty) replaying t1.
		// Exact wire shape emitted by claude 2.1.339 (2026-12-10) over --input-format stream-json.
		if _, _, err := st.Append(event.Event{
			ID: "e5", Kind: event.TurnStarted, Session: "s1", Turn: "t2", Time: now,
			Text: "", Attachments: att, ReplayFrom: "t1", Continuity: "replay",
		}); err != nil {
			t.Fatal(err)
		}

		freshReq := `{
			"model":"claude-sonnet",
			"tools":[{"name":"Bash","type":"function"}],
			"system":[{"type":"text","text":"sys"}],
			"messages":[
				{"role":"user","content":[
					{"type":"text","text":"<system-reminder>standing</system-reminder>"},
					{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AAAA"}},
					{"type":"text","text":"` + harness.ImageOnlyPrompt + `\n"},
					{"type":"text","text":"[Image: source: /private/tmp/claude-1/images/1.png]"}
				]},
				{"role":"system","content":[{"type":"text","text":"<env>cwd</env>"}]}
			]
		}`
		r := New(st)
		rw := r.Rewrite("s1", "t2", []byte(freshReq))
		if rw.Refuse != nil {
			t.Fatalf("claude replay refused: %s", string(rw.Refuse.Body))
		}
		if rw.Body == nil {
			t.Fatal("claude replay returned nil body (did not match fresh layout)")
		}
		s := string(rw.Body)
		if !strings.Contains(s, `"type":"image"`) || !strings.Contains(s, `"data":"AAAA"`) {
			t.Fatalf("replayed claude request dropped image block: %s", s)
		}
		if !strings.Contains(s, `"first"`) || !strings.Contains(s, `"ok"`) {
			t.Fatalf("replayed claude request missing turn 1 history: %s", s)
		}
		if strings.Contains(s, "[Image: source:") {
			t.Fatalf("replayed claude request should not carry synthetic temp source marker: %s", s)
		}
	})

	t.Run("claude keeps literal source-note-shaped user prompt", func(t *testing.T) {
		st := openReplayStore(t)
		if _, _, err := st.Append(event.Event{ID: "e1", Kind: event.TurnStarted, Session: "s1", Turn: "t1", Time: now, Text: "first"}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.Append(event.Event{ID: "e2", Kind: event.ModelRequested, Session: "s1", Turn: "t1", Exchange: "ex1", Time: now}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.Append(event.Event{ID: "e3", Kind: event.ModelResponded, Session: "s1", Turn: "t1", Exchange: "ex1", Time: now, Status: 200, StopReason: "end_turn"}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.Append(event.Event{ID: "e4", Kind: event.TurnCompleted, Session: "s1", Turn: "t1", Time: now}); err != nil {
			t.Fatal(err)
		}
		if err := st.KeepCall(body.Call{
			Exchange: "ex1", Session: "s1", Vendor: "anthropic", Time: now,
			Top: json.RawMessage(`{"model":"claude-sonnet"}`),
			Pieces: []body.Piece{
				{Kind: body.Tool, Label: "Bash", JSON: json.RawMessage(`{"name":"Bash","type":"function"}`)},
				{Kind: body.System, JSON: json.RawMessage(`{"type":"text","text":"sys"}`)},
				{Kind: body.Message, Label: "user", JSON: json.RawMessage(`{"role":"user","content":[{"type":"text","text":"first"}]}`)},
				{Kind: body.Message, Label: "system", JSON: json.RawMessage(`{"role":"system","content":[{"type":"text","text":"<env>cwd</env>"}]}`)},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if err := st.KeepReply(body.Reply{
			Exchange: "ex1",
			Message:  json.RawMessage(`{"role":"assistant","content":[{"type":"text","text":"ok"}]}`),
			Status:   200, Stop: "end_turn", Time: now,
		}); err != nil {
			t.Fatal(err)
		}

		// Text-only continuation whose literal prompt looks like a Claude image source note.
		const literalPrompt = "[Image: source: /tmp/a.png]"
		if _, _, err := st.Append(event.Event{
			ID: "e5", Kind: event.TurnStarted, Session: "s1", Turn: "t2", Time: now,
			Text: literalPrompt, ReplayFrom: "t1", Continuity: "replay",
		}); err != nil {
			t.Fatal(err)
		}
		freshReq := `{
			"model":"claude-sonnet",
			"tools":[{"name":"Bash","type":"function"}],
			"system":[{"type":"text","text":"sys"}],
			"messages":[
				{"role":"user","content":[
					{"type":"text","text":"<system-reminder>standing</system-reminder>"},
					{"type":"text","text":"` + literalPrompt + `"}
				]},
				{"role":"system","content":[{"type":"text","text":"<env>cwd</env>"}]}
			]
		}`
		r := New(st)
		rw := r.Rewrite("s1", "t2", []byte(freshReq))
		if rw.Refuse != nil {
			t.Fatalf("claude replay refused literal source-note prompt: %s", string(rw.Refuse.Body))
		}
		if rw.Body == nil || !strings.Contains(string(rw.Body), literalPrompt) {
			t.Fatalf("claude replay lost literal prompt: %s", string(rw.Body))
		}

		// Image turn whose literal prompt ALSO looks like a source note, followed by
		// Claude's own trailing source note: skips only the trailing note.
		if _, _, err := st.Append(event.Event{
			ID: "e6", Kind: event.TurnStarted, Session: "s1", Turn: "t3", Time: now,
			Text: literalPrompt, Attachments: att, ReplayFrom: "t1", Continuity: "replay",
		}); err != nil {
			t.Fatal(err)
		}
		freshImgReq := `{
			"model":"claude-sonnet",
			"tools":[{"name":"Bash","type":"function"}],
			"system":[{"type":"text","text":"sys"}],
			"messages":[
				{"role":"user","content":[
					{"type":"text","text":"<system-reminder>standing</system-reminder>"},
					{"type":"image","source":{"type":"base64","media_type":"image/png","data":"DDDD"}},
					{"type":"text","text":"` + literalPrompt + `"},
					{"type":"text","text":"[Image: source: /private/tmp/claude-1/images/1.png]"}
				]},
				{"role":"system","content":[{"type":"text","text":"<env>cwd</env>"}]}
			]
		}`
		rw2 := r.Rewrite("s1", "t3", []byte(freshImgReq))
		if rw2.Refuse != nil {
			t.Fatalf("claude image replay refused literal source-note prompt: %s", string(rw2.Refuse.Body))
		}
		s2 := string(rw2.Body)
		if !strings.Contains(s2, `"data":"DDDD"`) || !strings.Contains(s2, literalPrompt) || strings.Contains(s2, "/private/tmp/claude-1/images/1.png") {
			t.Fatalf("unexpected image replay body: %s", s2)
		}
	})

	t.Run("codex preserves input_image on both combined and preceding user image items", func(t *testing.T) {
		st := openReplayStore(t)
		if _, _, err := st.Append(event.Event{ID: "e1", Kind: event.TurnStarted, Session: "s1", Turn: "t1", Time: now, Text: "first"}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.Append(event.Event{ID: "e2", Kind: event.ModelRequested, Session: "s1", Turn: "t1", Exchange: "ex1", Time: now}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.Append(event.Event{ID: "e3", Kind: event.ModelResponded, Session: "s1", Turn: "t1", Exchange: "ex1", Time: now, Status: 200, StopReason: "completed"}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.Append(event.Event{ID: "e4", Kind: event.TurnCompleted, Session: "s1", Turn: "t1", Time: now}); err != nil {
			t.Fatal(err)
		}
		ctxItem := json.RawMessage(`{"type":"message","role":"developer","content":[{"type":"input_text","text":"env"}],"internal_chat_message_metadata_passthrough":{"content_item_kinds":["environments.environment_context"]}}`)
		t1Prompt := json.RawMessage(`{"type":"message","role":"user","content":[{"type":"input_text","text":"first"}],"internal_chat_message_metadata_passthrough":{"content_item_kinds":["user.text"]}}`)
		if err := st.KeepCall(body.Call{
			Exchange: "ex1", Session: "s1", Vendor: "openai", Time: now,
			Top: json.RawMessage(`{"model":"gpt-5","prompt_cache_key":"thr_1"}`),
			Pieces: []body.Piece{
				{Kind: body.Tool, Label: "Bash", JSON: json.RawMessage(`{"name":"Bash","type":"function"}`)},
				{Kind: body.InputItem, JSON: ctxItem},
				{Kind: body.InputItem, JSON: t1Prompt},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if err := st.KeepReply(body.Reply{
			Exchange: "ex1",
			Message:  json.RawMessage(`[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}]`),
			Status:   200, Stop: "completed", Time: now,
		}); err != nil {
			t.Fatal(err)
		}

		// Turn 2: image-only turn with a preceding user image item before prompt item.
		if _, _, err := st.Append(event.Event{
			ID: "e5", Kind: event.TurnStarted, Session: "s1", Turn: "t2", Time: now,
			Text: "", Attachments: att, ReplayFrom: "t1", Continuity: "replay",
		}); err != nil {
			t.Fatal(err)
		}
		freshReq := `{
			"model":"gpt-5",
			"tools":[{"name":"Bash","type":"function"}],
			"prompt_cache_key":"thr_2",
			"input":[
				{"type":"message","role":"developer","content":[{"type":"input_text","text":"env"}],"internal_chat_message_metadata_passthrough":{"content_item_kinds":["environments.environment_context"]}},
				{"type":"message","role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,BBBB"}],"internal_chat_message_metadata_passthrough":{"content_item_kinds":["user.image"]}},
				{"type":"message","role":"user","content":[{"type":"input_text","text":"` + harness.ImageOnlyPrompt + `"}],"internal_chat_message_metadata_passthrough":{"content_item_kinds":["user.text"]}}
			]
		}`
		r := NewCodex(st)
		rw := r.Rewrite("s1", "t2", []byte(freshReq))
		if rw.Refuse != nil {
			t.Fatalf("codex replay refused: %s", string(rw.Refuse.Body))
		}
		if rw.Body == nil {
			t.Fatal("codex replay returned nil body")
		}
		s := string(rw.Body)
		if !strings.Contains(s, `"type":"input_image"`) || !strings.Contains(s, "data:image/png;base64,BBBB") {
			t.Fatalf("replayed codex request dropped input_image: %s", s)
		}
		if !strings.Contains(s, `"first"`) || !strings.Contains(s, `"done"`) {
			t.Fatalf("replayed codex request missing turn 1 history: %s", s)
		}
	})

	t.Run("opencode chatCompletions preserves image_url on image-only and text+image turns", func(t *testing.T) {
		st := openReplayStore(t)
		if _, _, err := st.Append(event.Event{ID: "e1", Kind: event.TurnStarted, Session: "s1", Turn: "t1", Time: now, Text: "first"}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.Append(event.Event{ID: "e2", Kind: event.ModelRequested, Session: "s1", Turn: "t1", Exchange: "ex1", Time: now}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.Append(event.Event{ID: "e3", Kind: event.ModelResponded, Session: "s1", Turn: "t1", Exchange: "ex1", Time: now, Status: 200, StopReason: "stop"}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.Append(event.Event{ID: "e4", Kind: event.TurnCompleted, Session: "s1", Turn: "t1", Time: now}); err != nil {
			t.Fatal(err)
		}
		if err := st.KeepCall(body.Call{
			Exchange: "ex1", Session: "s1", Vendor: "openrouter", Time: now,
			Top: json.RawMessage(`{"model":"m/vision"}`),
			Pieces: []body.Piece{
				{Kind: body.Tool, Label: "Bash", JSON: json.RawMessage(`{"name":"Bash","type":"function"}`)},
				{Kind: body.Message, Label: "system", JSON: json.RawMessage(`{"role":"system","content":"sys"}`)},
				{Kind: body.Message, Label: "user", JSON: json.RawMessage(`{"role":"user","content":"first"}`)},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if err := st.KeepReply(body.Reply{
			Exchange: "ex1",
			Message:  json.RawMessage(`{"role":"assistant","content":"ok"}`),
			Status:   200, Stop: "stop", Time: now,
		}); err != nil {
			t.Fatal(err)
		}

		// Turn 2: image-only turn via opencode -f.
		if _, _, err := st.Append(event.Event{
			ID: "e5", Kind: event.TurnStarted, Session: "s1", Turn: "t2", Time: now,
			Text: "", Attachments: att, ReplayFrom: "t1", Continuity: "replay",
		}); err != nil {
			t.Fatal(err)
		}
		freshReq := `{
			"model":"m/vision",
			"tools":[{"name":"Bash","type":"function"}],
			"messages":[
				{"role":"system","content":"sys"},
				{"role":"user","content":[
					{"type":"text","text":"` + harness.ImageOnlyPrompt + `"},
					{"type":"image_url","image_url":{"url":"data:image/png;base64,CCCC"}}
				]}
			]
		}`
		r := NewChatCompletions(st)
		rw := r.Rewrite("s1", "t2", []byte(freshReq))
		if rw.Refuse != nil {
			t.Fatalf("opencode replay refused: %s", string(rw.Refuse.Body))
		}
		if rw.Body == nil {
			t.Fatal("opencode replay returned nil body")
		}
		s := string(rw.Body)
		if !strings.Contains(s, `"type":"image_url"`) || !strings.Contains(s, "data:image/png;base64,CCCC") {
			t.Fatalf("replayed opencode request dropped image_url: %s", s)
		}
		if !strings.Contains(s, `"first"`) || !strings.Contains(s, `"ok"`) {
			t.Fatalf("replayed opencode request missing turn 1 history: %s", s)
		}
	})
}

func TestClaudeReplayImageRequestByteCap(t *testing.T) {
	// Build a fresh Claude Code request carrying count base64 image blocks of
	// imgBytes encoded bytes each, identified by tag so tests can verify which
	// turns' images stayed vs were summarised.
	freshImgReq := func(prompt, tag string, count, imgBytes int) string {
		var blocks strings.Builder
		blocks.WriteString(`{"type":"text","text":"<system-reminder>standing rules</system-reminder>"}`)
		for i := 0; i < count; i++ {
			prefix := fmt.Sprintf("%s_%d_", tag, i)
			data := prefix + strings.Repeat("A", max(0, imgBytes-len(prefix)))
			fmt.Fprintf(&blocks, `,{"type":"image","source":{"type":"base64","media_type":"image/png","data":%q}}`, data)
		}
		fmt.Fprintf(&blocks, `,{"type":"text","text":%q}`, prompt)
		return fmt.Sprintf(`{"model":"claude-sonnet-4-6","system":[{"type":"text","text":"sys"}],"tools":[{"name":"Bash","type":"function"}],"messages":[{"role":"user","content":[%s]},{"role":"system","content":[{"type":"text","text":"<env>cwd</env>"}]}]}`, blocks.String())
	}
	recordTurn := func(t *testing.T, src *fakeSource, turn, ex, reqJSON, replyText string) {
		t.Helper()
		src.addCall(t, turn, ex, reqJSON, fmt.Sprintf(`{"role":"assistant","content":[{"type":"text","text":%q}]}`, replyText), "end_turn")
		src.setEnd(turn, store.TurnEnd{Closed: true, ExitCode: intp(0)})
	}
	findStep := func(evs []event.Event) *event.HistoryStep {
		for _, e := range evs {
			if e.Kind == event.HistoryShortened {
				return e.History
			}
		}
		return nil
	}

	t.Run("production byte budget math matches Anthropic 32 MiB limit", func(t *testing.T) {
		r := New(newSource())
		if got := r.f.maxRequestBytes(); got != 32<<20 {
			t.Fatalf("claude maxRequestBytes = %d, want %d", got, 32<<20)
		}
		if got := r.historyByteBudget(0); got != 26<<20 {
			t.Fatalf("historyByteBudget(0) = %d, want %d", got, 26<<20)
		}
		if got := r.historyByteBudget(12 << 20); got != 14<<20 {
			t.Fatalf("historyByteBudget(12MiB) = %d, want %d", got, 14<<20)
		}
		if got := r.historyByteBudget(20 << 20); got != 6<<20 {
			t.Fatalf("historyByteBudget(20MiB) = %d, want %d", got, 6<<20)
		}
		if got := r.historyByteBudget(30 << 20); got != 1 {
			t.Fatalf("historyByteBudget(30MiB) = %d, want 1 (never disables cap)", got)
		}
		if got := NewCodex(newSource()).historyByteBudget(20 << 20); got != 0 {
			t.Fatalf("codex historyByteBudget = %d, want 0", got)
		}
		if got := NewChatCompletions(newSource()).historyByteBudget(20 << 20); got != 0 {
			t.Fatalf("chatCompletions historyByteBudget = %d, want 0", got)
		}
	})

	// Scale the 32 MiB cap / 6 MiB headroom down by 1024 (32 KiB / 6 KiB) so
	// multi-turn Rewrite tests exercise the exact same byte-budget ratios
	// quickly under -race.
	const (
		scaledCap      = 32 << 10
		scaledHeadroom = 6 << 10
	)
	newScaled := func(src *fakeSource) *Replayer {
		r := New(src)
		r.maxReqBytes = scaledCap
		r.reqHeadroom = scaledHeadroom
		return r
	}

	t.Run("three turns with three 3 MiB raw images each stay under 32 MiB", func(t *testing.T) {
		src := newSource()
		r := newScaled(src)
		// 3 MiB raw -> 4 MiB base64 each (scaled: 4 KiB); 3 per turn = 12 KiB/turn.
		// Three turns total ~36 KiB (> 32 KiB cap) while approxTokens stays well
		// under the 80,000 token budget.
		const imgB64 = 4 << 10

		// Turn 1: fresh, not replayed.
		src.addTurn("t1", "inspect batch 1", "")
		recordTurn(t, src, "t1", "ex1", freshImgReq("inspect batch 1", "IMG1", 3, imgB64), "saw batch 1")

		// Turn 2: 12 KiB history + 12 KiB new = ~24 KiB <= 26 KiB ceiling -> t1 kept whole.
		src.addTurn("t2", "inspect batch 2", "t1")
		rw2 := r.Rewrite("s", "t2", []byte(freshImgReq("inspect batch 2", "IMG2", 3, imgB64)))
		if rw2.Refuse != nil || rw2.Body == nil {
			t.Fatalf("t2 rewrite failed: refuse=%v events=%+v", rw2.Refuse, rw2.Events)
		}
		if len(rw2.Body) >= scaledCap {
			t.Fatalf("t2 body = %d bytes, want < %d", len(rw2.Body), scaledCap)
		}
		if st := findStep(rw2.Events); st != nil {
			t.Fatalf("t2 unexpectedly shortened: %+v", st)
		}
		if !strings.Contains(string(rw2.Body), "IMG1_0_") || !strings.Contains(string(rw2.Body), "IMG2_0_") {
			t.Fatalf("t2 should keep both t1 and t2 images")
		}
		recordTurn(t, src, "t2", "ex2", string(rw2.Body), "saw batch 2")

		// Turn 3: 24 KiB history + 12 KiB new = ~36 KiB > 32 KiB -> t1 summarised,
		// t2 kept whole, total stays well below 32 KiB.
		src.addTurn("t3", "inspect batch 3", "t2")
		rw3 := r.Rewrite("s", "t3", []byte(freshImgReq("inspect batch 3", "IMG3", 3, imgB64)))
		if rw3.Refuse != nil || rw3.Body == nil {
			t.Fatalf("t3 rewrite failed: refuse=%v events=%+v", rw3.Refuse, rw3.Events)
		}
		if len(rw3.Body) >= scaledCap {
			t.Fatalf("t3 body = %d bytes, want < %d", len(rw3.Body), scaledCap)
		}
		step := findStep(rw3.Events)
		if step == nil {
			t.Fatalf("t3 expected history.shortened event, got %+v", rw3.Events)
		}
		if step.BudgetBytes <= 0 || step.BeforeBytes <= step.BudgetBytes || step.AfterBytes > step.BudgetBytes {
			t.Fatalf("t3 byte step fields invalid: %+v", step)
		}
		if step.TurnsSummarised != 1 || step.NewestShortened {
			t.Fatalf("t3 want only oldest turn summarised (t2 kept whole), got %+v", step)
		}
		s3 := string(rw3.Body)
		if strings.Contains(s3, "IMG1_0_") {
			t.Fatalf("t3 still carries t1 image payload after byte-cap trimming")
		}
		if !strings.Contains(s3, "IMG2_0_") || !strings.Contains(s3, "IMG3_0_") {
			t.Fatalf("t3 should preserve t2 and t3 images")
		}
		if !strings.Contains(s3, "inspect batch 1") || !strings.Contains(s3, "saw batch 1") {
			t.Fatalf("t3 summary lost t1 text/reply")
		}
		if !strings.Contains(s3, "<system-reminder>standing rules</system-reminder>") {
			t.Fatalf("t3 lost standing context")
		}
	})

	t.Run("consecutive turns at 15 MiB raw cap trim prior turn images under 32 MiB", func(t *testing.T) {
		src := newSource()
		r := newScaled(src)
		// 15 MiB raw -> 20 MiB base64 (4 images x 5 MiB; scaled: 4 x 5 KiB = 20 KiB).
		// Two turns at this cap would be ~40 KiB without byte-cap trimming.
		const imgB64 = 5 << 10

		src.addTurn("t1", "max batch 1", "")
		recordTurn(t, src, "t1", "ex1", freshImgReq("max batch 1", "MAX1", 4, imgB64), "reply 1")

		src.addTurn("t2", "max batch 2", "t1")
		rw2 := r.Rewrite("s", "t2", []byte(freshImgReq("max batch 2", "MAX2", 4, imgB64)))
		if rw2.Refuse != nil || rw2.Body == nil {
			t.Fatalf("t2 rewrite failed: refuse=%v events=%+v", rw2.Refuse, rw2.Events)
		}
		if len(rw2.Body) >= scaledCap {
			t.Fatalf("t2 body = %d bytes, want < %d", len(rw2.Body), scaledCap)
		}
		step2 := findStep(rw2.Events)
		if step2 == nil || !step2.NewestShortened || step2.TurnsSummarised != 1 || step2.BudgetBytes <= 0 {
			t.Fatalf("t2 want newest turn summarised by byte cap, got %+v", step2)
		}
		s2 := string(rw2.Body)
		if strings.Contains(s2, "MAX1_0_") {
			t.Fatalf("t2 still carries t1 images")
		}
		if !strings.Contains(s2, "MAX2_0_") || !strings.Contains(s2, "max batch 1") || !strings.Contains(s2, "reply 1") ||
			!strings.Contains(s2, "<system-reminder>standing rules</system-reminder>") {
			t.Fatalf("t2 missing current images, t1 summary, or standing context")
		}
		recordTurn(t, src, "t2", "ex2", s2, "reply 2")

		// Turn 3 at the same 15 MiB cap keeps both t1 and t2 in the summary and
		// stays under 32 MiB.
		src.addTurn("t3", "max batch 3", "t2")
		rw3 := r.Rewrite("s", "t3", []byte(freshImgReq("max batch 3", "MAX3", 4, imgB64)))
		if rw3.Refuse != nil || rw3.Body == nil {
			t.Fatalf("t3 rewrite failed: refuse=%v events=%+v", rw3.Refuse, rw3.Events)
		}
		if len(rw3.Body) >= scaledCap {
			t.Fatalf("t3 body = %d bytes, want < %d", len(rw3.Body), scaledCap)
		}
		s3 := string(rw3.Body)
		if strings.Contains(s3, "MAX2_0_") || !strings.Contains(s3, "MAX3_0_") {
			t.Fatalf("t3 expected MAX2 dropped and MAX3 kept")
		}
		if !strings.Contains(s3, "max batch 1") || !strings.Contains(s3, "max batch 2") ||
			!strings.Contains(s3, "<system-reminder>standing rules</system-reminder>") {
			t.Fatalf("t3 lost earlier summary logs or standing context")
		}
	})

	t.Run("text follow-up after 15 MiB raw turn keeps prior images whole", func(t *testing.T) {
		src := newSource()
		r := newScaled(src)
		const imgB64 = 5 << 10

		src.addTurn("t1", "max batch 1", "")
		recordTurn(t, src, "t1", "ex1", freshImgReq("max batch 1", "KEEP1", 4, imgB64), "reply 1")

		src.addTurn("t2", "what is in the top left?", "t1")
		rw2 := r.Rewrite("s", "t2", []byte(freshImgReq("what is in the top left?", "", 0, 0)))
		if rw2.Refuse != nil || rw2.Body == nil {
			t.Fatalf("t2 rewrite failed: refuse=%v events=%+v", rw2.Refuse, rw2.Events)
		}
		if len(rw2.Body) >= scaledCap {
			t.Fatalf("t2 body = %d bytes, want < %d", len(rw2.Body), scaledCap)
		}
		if st := findStep(rw2.Events); st != nil {
			t.Fatalf("text follow-up should keep t1 images whole, got step %+v", st)
		}
		if !strings.Contains(string(rw2.Body), "KEEP1_0_") {
			t.Fatalf("text follow-up dropped t1 images")
		}
	})

	t.Run("WhatIf accounts for tools and system size matching live byte cap", func(t *testing.T) {
		src := newSource()
		r := newScaled(src)
		// Scaled 32 KiB cap / 6 KiB headroom -> 26 KiB ceiling.
		// Turn 1 has 24 KiB of images; Turn 2 has a small text prompt + 3 KiB
		// of tool definitions, so history (24 KiB) + tools/system/prompt (>3 KiB)
		// > 26 KiB ceiling. Both live Rewrite and WhatIf's on arm must trim t1,
		// while WhatIf's off arm keeps t1 untouched.
		bigTools := fmt.Sprintf(`[{"name":"t","description":%q,"input_schema":{"type":"object"}}]`, strings.Repeat("d", 3<<10))
		freshWithTools := func(prompt, tag string, count, imgBytes int) string {
			var blocks strings.Builder
			blocks.WriteString(`{"type":"text","text":"<system-reminder>standing rules</system-reminder>"}`)
			for i := 0; i < count; i++ {
				prefix := fmt.Sprintf("%s_%d_", tag, i)
				data := prefix + strings.Repeat("A", max(0, imgBytes-len(prefix)))
				fmt.Fprintf(&blocks, `,{"type":"image","source":{"type":"base64","media_type":"image/png","data":%q}}`, data)
			}
			fmt.Fprintf(&blocks, `,{"type":"text","text":%q}`, prompt)
			return fmt.Sprintf(`{"model":"claude-sonnet-4-6","system":[{"type":"text","text":"sys"}],"tools":%s,"messages":[{"role":"user","content":[%s]},{"role":"system","content":[{"type":"text","text":"<env>cwd</env>"}]}]}`, bigTools, blocks.String())
		}

		src.addTurn("t1", "inspect large image", "")
		recordTurn(t, src, "t1", "ex1", freshWithTools("inspect large image", "WI1", 4, 6<<10), "reply 1")

		src.addTurn("t2", "short follow-up", "t1")
		req2 := freshWithTools("short follow-up", "", 0, 0)
		rw2 := r.Rewrite("s", "t2", []byte(req2))
		if rw2.Refuse != nil || rw2.Body == nil {
			t.Fatalf("t2 rewrite failed: refuse=%v events=%+v", rw2.Refuse, rw2.Events)
		}
		liveStep := findStep(rw2.Events)
		if liveStep == nil || liveStep.BudgetBytes <= 0 || liveStep.TurnsSummarised != 1 {
			t.Fatalf("live t2 want byte-cap summary step, got %+v", liveStep)
		}
		recordTurn(t, src, "t2", "ex2", string(rw2.Body), "reply 2")

		turns, err := r.WhatIf("s", settings.DefaultHistoryBudget)
		if err != nil {
			t.Fatalf("WhatIf: %v", err)
		}
		if len(turns) != 2 {
			t.Fatalf("WhatIf turns = %d, want 2", len(turns))
		}
		w2 := turns[1]
		if w2.Off.Step != nil {
			t.Fatalf("WhatIf off arm should never fit, got %+v", w2.Off.Step)
		}
		if w2.On.Step == nil || w2.On.Step.BudgetBytes <= 0 || w2.On.Step.TurnsSummarised != 1 {
			t.Fatalf("WhatIf on arm missed byte-cap shortening with large tools: %+v", w2.On.Step)
		}
		if w2.On.Tokens >= w2.Off.Tokens {
			t.Fatalf("WhatIf on arm (%d tokens) did not shrink vs off arm (%d tokens)", w2.On.Tokens, w2.Off.Tokens)
		}
	})

	t.Run("one-byte cap keeps a tiny exchange instead of growing it into a summary", func(t *testing.T) {
		src := newSource()
		r := newScaled(src)
		// Turn 1: one small exchange (~200 bytes, no images, smaller than summaryHead).
		t1Req := `{"model":"claude-sonnet-4-6","system":[{"type":"text","text":"sys"}],"tools":[{"name":"Bash","type":"function"}],"messages":[{"role":"user","content":[{"type":"text","text":"hi"}]},{"role":"system","content":[{"type":"text","text":"<env>cwd</env>"}]}]}`
		src.addTurn("t1", "hi", "")
		recordTurn(t, src, "t1", "ex1", t1Req, "ok")

		// Turn 2: fresh request exceeds scaledCap - scaledHeadroom (26 KiB), so
		// historyByteBudget returns 1. Summarising+folding t1 would produce a
		// ~650-byte summary larger than t1 itself, so fit must keep t1 unchanged
		// and emit no history.shortened step.
		src.addTurn("t2", "huge batch", "t1")
		req2 := freshImgReq("huge batch", "HUGE2", 7, 4<<10) // ~28 KiB > 26 KiB
		if got := r.historyByteBudget(len(req2)); got != 1 {
			t.Fatalf("historyByteBudget = %d, want 1", got)
		}
		rw2 := r.Rewrite("s", "t2", []byte(req2))
		if rw2.Refuse != nil || rw2.Body == nil {
			t.Fatalf("t2 rewrite failed: refuse=%v events=%+v", rw2.Refuse, rw2.Events)
		}
		if st := findStep(rw2.Events); st != nil {
			t.Fatalf("t2 should not emit a step that grows history: %+v", st)
		}
		s2 := string(rw2.Body)
		if strings.Contains(s2, summaryMark) {
			t.Fatalf("t2 replaced tiny exchange with larger summary")
		}
		if !strings.Contains(s2, `"text":"hi"`) || !strings.Contains(s2, `"text":"ok"`) {
			t.Fatalf("t2 lost original tiny exchange")
		}
		// Verify directly on fit that returned history bytes never exceed input bytes.
		h1, err := r.history("s", "t1", true)
		if err != nil {
			t.Fatalf("history: %v", err)
		}
		beforeBytes := 0
		for _, m := range h1.messages {
			beforeBytes += len(m)
		}
		gotH, step := r.fit("s", "t1", h1, "claude-sonnet-4-6", settings.DefaultHistoryBudget, 1)
		if step != nil {
			t.Fatalf("fit returned step %+v on tiny exchange under 1-byte cap", step)
		}
		afterBytes := 0
		for _, m := range gotH.messages {
			afterBytes += len(m)
		}
		if afterBytes > beforeBytes {
			t.Fatalf("fit grew history from %d to %d bytes", beforeBytes, afterBytes)
		}
	})

	t.Run("one-byte cap still shrinks a large image turn and reports actual after_bytes", func(t *testing.T) {
		src := newSource()
		r := newScaled(src)
		src.addTurn("t1", "old large batch", "")
		recordTurn(t, src, "t1", "ex1", freshImgReq("old large batch", "OLD1", 2, 4<<10), "saw old")

		// Turn 2 exceeds 26 KiB -> historyByteBudget returns 1. Summarising+folding
		// t1 shrinks ~8 KiB down to the summary shell (~700 bytes), which is still
		// > 1 byte; fit must keep the reduction and report AfterBytes > BudgetBytes.
		src.addTurn("t2", "huge batch", "t1")
		req2 := freshImgReq("huge batch", "HUGE2", 7, 4<<10)
		rw2 := r.Rewrite("s", "t2", []byte(req2))
		if rw2.Refuse != nil || rw2.Body == nil {
			t.Fatalf("t2 rewrite failed: refuse=%v events=%+v", rw2.Refuse, rw2.Events)
		}
		step := findStep(rw2.Events)
		if step == nil {
			t.Fatalf("t2 expected byte-cap reduction step")
		}
		if step.BudgetBytes != 1 || step.AfterBytes >= step.BeforeBytes || step.AfterBytes <= step.BudgetBytes {
			t.Fatalf("t2 want BudgetBytes=1, AfterBytes < BeforeBytes, AfterBytes > BudgetBytes; got %+v", step)
		}
		if strings.Contains(string(rw2.Body), "OLD1_0_") {
			t.Fatalf("t2 still carries OLD1 image under 1-byte cap")
		}
	})
}
