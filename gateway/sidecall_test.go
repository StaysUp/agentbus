package gateway

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/staysup/agentbus/adapter"
	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/adapter/chatcompletions"
	"github.com/staysup/agentbus/adapter/gemini"
	"github.com/staysup/agentbus/adapter/openai"
	"github.com/staysup/agentbus/event"
)

// sideCase is one harness's side call and one call of its own line, on the
// same turn, in the harness's API format.
type sideCase struct {
	name    string
	a       adapter.Adapter
	path    string // the vendor path after /s/<session>/t/<turn>
	side    string // the side call's request, as the harness sends it
	main    string // a call of the agent's own line: it offers tools
	reply   string // the vendor's reply to either, ending with a stop
	replyCT string
}

// Claude Code 2.1.341's auto-mode check of a command, as it sent it to a
// local listener on 2026-12-15 (cut to its shape): claude-sonnet-5, its own
// system prompt, the CLAUDE.md and the transcript as user messages,
// max_tokens 64 (a second try has 8192), thinking off, not streamed, and no
// tools. On 2026-12-13 turn t_3ef57837010a04ee made about 22 of them, and
// each one's "<severity>N</severity>" was recorded with a turn.completed and
// shown as the agent's reply.
const claudeCheck = `{"model":"claude-sonnet-5","max_tokens":64,"thinking":{"type":"disabled"},` +
	`"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.341.72a; cc_entrypoint=sdk-cli;"},` +
	`{"type":"text","text":"You are a security monitor for autonomous AI coding agents."}],` +
	`"messages":[{"role":"user","content":[{"type":"text","text":"The following is the user's CLAUDE.md configuration."}]},` +
	`{"role":"user","content":[{"type":"text","text":"<transcript>\n"},` +
	`{"type":"text","text":"{\"user\":\"fetch example.com with curl and tell me the title\"}\n","cache_control":{"type":"ephemeral"}},` +
	`{"type":"text","text":"{\"Bash\":\"curl -s https://example.com/ | head -1\"}\n","cache_control":{"type":"ephemeral"}},` +
	`{"type":"text","text":"</transcript>\n"}]}],"metadata":{"user_id":"u"}}`

var sideCases = []sideCase{
	{
		name: "claude", a: anthropic.Adapter{}, path: "/v1/messages?beta=true",
		side: claudeCheck,
		main: `{"model":"claude-opus-5-5","stream":false,"tools":[{"name":"Bash","input_schema":{"type":"object"}}],` +
			`"system":[{"type":"text","text":"You are a Claude agent."}],"messages":[{"role":"user","content":"fetch example.com with curl and tell me the title"}]}`,
		reply:   `{"id":"m","type":"message","role":"assistant","model":"claude-sonnet-5","content":[{"type":"text","text":"<thinking>reads a public page</thinking><severity>5</severity>"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":5}}`,
		replyCT: "application/json",
	},
	// codex-cli 0.164.0 made no side call in a probe turn (t_e7396312cc2d3147,
	// 2026-12-15: two calls, both offering exec and the rest). Its own
	// compaction asks with a fixed prompt ("You are performing a CONTEXT
	// CHECKPOINT COMPACTION", in its binary); this is the rule's shape in its
	// format, a request with no tools, not a call seen on the wire.
	{
		name: "codex", a: openai.Adapter{}, path: "/backend-api/codex/responses",
		side:    `{"model":"gpt-6.1-sol","instructions":"You are performing a CONTEXT CHECKPOINT COMPACTION.","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"list the files"}]}]}`,
		main:    `{"model":"gpt-6.1-sol","tools":[{"type":"function","name":"exec","parameters":{"type":"object"}}],"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"list the files"}]}]}`,
		reply:   `{"model":"gpt-6.1-sol","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"summary"}]}],"usage":{"input_tokens":5,"output_tokens":1}}`,
		replyCT: "application/json",
	},
	// OpenCode's title call (session/prompt.ts, ensureTitle, opencode 54b4698):
	// the same model, a title system prompt, the person's words, no tools.
	// AgentBus turns its title agent off (harness/opencode.go), so a probe
	// turn made none (t_1800b2b96701a259, 2026-12-15); a person's own config
	// or a later OpenCode may still send it.
	{
		name: "opencode", a: chatcompletions.Adapter{}, path: "/v1/chat/completions",
		side:    `{"model":"deepseek/deepseek-v4.1-flash","messages":[{"role":"system","content":"You are a title generator. You output ONLY a thread title."},{"role":"user","content":"list the files"}],"stream":false}`,
		main:    `{"model":"deepseek/deepseek-v4.1-flash","tools":[{"type":"function","function":{"name":"shell","parameters":{"type":"object"}}}],"messages":[{"role":"system","content":"You are opencode."},{"role":"user","content":"list the files"}],"stream":false}`,
		reply:   `{"id":"c","object":"chat.completion","model":"deepseek/deepseek-v4.1-flash","choices":[{"index":0,"message":{"role":"assistant","content":"Listing files"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2}}`,
		replyCT: "application/json",
	},
	// agy made no side call in a probe turn (t_4a35cadda370b4aa, 2026-12-15:
	// three calls on gemini-4-hydrogen-high, each offering run_command and
	// the rest); this is the rule's shape in its format, not a call seen on
	// the wire.
	{
		name: "agy", a: gemini.Adapter{}, path: "/v1internal:generateContent",
		side:    `{"model":"gemini-4-hydrogen-high","project":"p","request":{"contents":[{"role":"user","parts":[{"text":"Summarise: list the files"}]}]}}`,
		main:    `{"model":"gemini-4-hydrogen-high","project":"p","request":{"tools":[{"functionDeclarations":[{"name":"run_command"}]}],"contents":[{"role":"user","parts":[{"text":"list the files"}]}]}}`,
		reply:   `{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"done"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1}}}`,
		replyCT: "application/json",
	},
}

// A side call is recorded on its turn with side on every event, and passed
// on as the harness sent it: never shown as the agent's reply and never a
// turn's end, so it has no turn.completed. A call of the agent's own line on
// the same turn still ends it.
func TestSideCallIsMarkedAndEndsNoTurn(t *testing.T) {
	for _, tc := range sideCases {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var got []string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				mu.Lock()
				got = append(got, string(b))
				mu.Unlock()
				w.Header().Set("Content-Type", tc.replyCT)
				io.WriteString(w, tc.reply)
			}))
			defer upstream.Close()
			u, _ := url.Parse(upstream.URL)
			mem := &event.Memory{}
			g := New(u, tc.a, mem)
			gw := httptest.NewServer(g)
			defer gw.Close()
			const turn = "t_5ide5ide5ide5ide"
			post := func(body string) {
				t.Helper()
				resp, err := rawClient().Post(gw.URL+"/s/s1/t/"+turn+tc.path, "application/json", strings.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				io.ReadAll(resp.Body)
				resp.Body.Close()
				settled(t, g, "s1", turn)
			}

			post(tc.side)
			sideEvs := mem.Events()
			mu.Lock()
			if len(got) != 1 || got[0] != tc.side {
				t.Errorf("the vendor got %q, want the side call as the harness sent it", got)
			}
			mu.Unlock()
			kinds := map[event.Kind]bool{}
			for _, e := range sideEvs {
				kinds[e.Kind] = true
				if !e.Side || e.Probe || e.Turn != turn {
					t.Errorf("side call's %s: side %v probe %v turn %q, want side on turn %s", e.Kind, e.Side, e.Probe, e.Turn, turn)
				}
			}
			if !kinds[event.ModelRequested] || !kinds[event.ModelResponded] {
				t.Errorf("side call's events = %v, want model.requested and model.responded", kinds)
			}
			if kinds[event.TurnCompleted] {
				t.Error("the side call's reply ended the turn: turn.completed recorded")
			}

			post(tc.main)
			mainEvs := mem.Events()[len(sideEvs):]
			ended := false
			for _, e := range mainEvs {
				ended = ended || e.Kind == event.TurnCompleted
				if e.Side {
					t.Errorf("the agent's own call's %s is marked side", e.Kind)
				}
			}
			if !ended {
				t.Error("the agent's own call that ended with a stop recorded no turn.completed")
			}
		})
	}
}

// A side call whose transcript holds a call the guard refused earlier goes on
// as the harness sent it, refused call and all; a call of the agent's own line
// with the same history still gets its refused call's real name back
// (fixHistory). Codex review, 2026-12-15.
func TestSideCallKeepsRefusedHistoryAsSent(t *testing.T) {
	var mu sync.Mutex
	var got []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, string(b))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, codexReply)
	}))
	defer upstream.Close()
	gw, _, g := newOpenAIGatewayOf(t, upstream.URL)
	history := `{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]},` +
		`{"type":"custom_tool_call","id":"ctc_1","status":"completed","call_id":"call_push","name":"AgentBusRefused_exec","input":"git push"},` +
		`{"type":"custom_tool_call_output","id":"o1","call_id":"call_push","output":"unknown tool"}`
	side := `{"model":"gpt-x","instructions":"Summarise.","input":[` + history + `]}`
	main := `{"model":"gpt-x","tools":[{"type":"custom","name":"exec"}],"input":[` + history + `]}`
	const turn = "t_5ide5ide5ide5ide"
	for _, body := range []string{side, main} {
		resp, err := rawClient().Post(gw.URL+"/s/s1/t/"+turn+"/backend-api/codex/responses", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		io.ReadAll(resp.Body)
		resp.Body.Close()
		settled(t, g, "s1", turn)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("the vendor got %d requests, want 2", len(got))
	}
	if got[0] != side {
		t.Errorf("the side call was changed:\ngot  %s\nwant %s", got[0], side)
	}
	if got[1] == main || strings.Contains(got[1], "AgentBusRefused_") {
		t.Errorf("the agent's own call kept the refused call's name: %s", got[1])
	}
}

// A side call never reaches the rewriter: it goes on as the harness sent it
// even when the rewriter would refuse or change every call, as it does when
// the store cannot be read, and no event of the rewriter's is recorded on it.
// The agent's own call still goes through the rewriter. CodeRabbit,
// 2026-12-15.
func TestSideCallSkipsTheRewriter(t *testing.T) {
	var mu sync.Mutex
	var got []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, string(b))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, codexReply)
	}))
	defer upstream.Close()
	gw, mem, g := newOpenAIGatewayOf(t, upstream.URL)
	var asked []string
	g.SetRewriter(rewriteFunc(func(_, _ string, b []byte) Rewrite {
		mu.Lock()
		asked = append(asked, string(b))
		mu.Unlock()
		return Rewrite{Refuse: &Refusal{Status: 409, ContentType: "application/json", Body: []byte(`{"error":"no"}`)},
			Events: []event.Event{{Kind: event.ReplayFailed, Error: "the store could not be read"}}}
	}))
	side := `{"model":"gpt-x","instructions":"Summarise.","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`
	main := `{"model":"gpt-x","tools":[{"type":"custom","name":"exec"}],"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`
	const turn = "t_5ide5ide5ide5ide"
	status := map[string]int{}
	for name, body := range map[string]string{"side": side, "main": main} {
		resp, err := rawClient().Post(gw.URL+"/s/s1/t/"+turn+"/backend-api/codex/responses", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		io.ReadAll(resp.Body)
		resp.Body.Close()
		status[name] = resp.StatusCode
		settled(t, g, "s1", turn)
	}
	mu.Lock()
	defer mu.Unlock()
	if status["side"] != 200 || len(got) != 1 || got[0] != side {
		t.Errorf("the side call was not sent as the harness sent it: status %d, vendor got %q", status["side"], got)
	}
	if status["main"] != 409 || len(asked) != 1 || asked[0] != main {
		t.Errorf("the rewriter was asked %q and the agent's own call got %d; want only the agent's own call, refused", asked, status["main"])
	}
	for _, e := range mem.Events() {
		if e.Kind == event.ReplayFailed && e.Side {
			t.Errorf("a rewriter's event was recorded on the side call: %+v", e)
		}
	}
}

// A rewriter that changes the request in place, in the slice it was given,
// still has the call recorded as the vendor got it: model.requested is read
// again whenever the body was replaced, not when the bytes look different.
// Codex review, 2026-12-15.
func TestInPlaceRewriteIsRecordedAsSent(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, codexReply)
	}))
	defer upstream.Close()
	gw, mem, g := newOpenAIGatewayOf(t, upstream.URL)
	g.SetRewriter(rewriteFunc(func(_, _ string, b []byte) Rewrite {
		i := bytes.Index(b, []byte(`"model":"m"`))
		if i < 0 {
			return Rewrite{}
		}
		b[i+len(`"model":"`)] = 'n'
		return Rewrite{Body: b}
	}))
	main := `{"model":"m","tools":[{"type":"custom","name":"exec"}],"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`
	const turn = "t_5ide5ide5ide5ide"
	resp, err := rawClient().Post(gw.URL+"/s/s1/t/"+turn+"/backend-api/codex/responses", "application/json", strings.NewReader(main))
	if err != nil {
		t.Fatal(err)
	}
	io.ReadAll(resp.Body)
	resp.Body.Close()
	settled(t, g, "s1", turn)
	for _, e := range mem.Events() {
		if e.Kind == event.ModelRequested {
			if e.Model != "n" {
				t.Errorf("model.requested records model %q, want the rewritten %q", e.Model, "n")
			}
			return
		}
	}
	t.Fatal("no model.requested")
}
