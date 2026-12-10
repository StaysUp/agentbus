package replay

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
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
