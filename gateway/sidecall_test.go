package gateway

import (
	"bytes"
	"fmt"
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

// lineCase is one API format's agent line and another program's call on the
// same turn: both offer tools, each under its own system prompt.
type lineCase struct {
	name    string
	a       adapter.Adapter
	path    string
	prompt  string // the turn's prompt, which the agent's calls carry
	main    string // the agent's first call
	again   string // the agent's next call: more tools, cache markers moved
	other   string // another program's call through the turn's gateway
	reply   string
	replyCT string
}

// Claude Code 2.1.341 on 2026-12-17, cut to its shape. Turn
// t_d2db0c737fbc4c92's shell ran `claude -p "Reply with the single word OK."
// --model haiku` four times; that shell has the turn's gateway variables, so
// each call went through the turn's gateway and its "OK" was shown as the
// turn's reply. The same run in turn t_223250bbcc7546d1 recorded both sides:
// the agent's system blocks (its billing header, "You are Claude Code, ...")
// were the same on each of its calls while its tools grew, and the
// `claude -p` sent a billing header and a system prompt of its own, other
// tools, and a session id of its own in metadata.user_id.
const (
	claudeMain = `{"model":"claude-opus-5-5","max_tokens":128000,"stream":false,` +
		`"metadata":{"user_id":"{\"session_id\":\"0f0248f9-b2ac-4f03-989d-4a01f80d78a7\"}"},` +
		`"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.341.d89; cc_entrypoint=sdk-cli;"},` +
		`{"type":"text","text":"You are Claude Code, Anthropic's official CLI for Claude, running within the Claude Agent SDK.","cache_control":{"type":"ephemeral","ttl":"1h"}},` +
		`{"type":"text","text":"# Environment\n - Primary working directory: /work/folder","cache_control":{"type":"ephemeral","ttl":"1h"}}],` +
		`"messages":[{"role":"user","content":[{"type":"text","text":"measure the haiku latency"}]}],` +
		`"tools":[{"name":"Bash","input_schema":{"type":"object"}},{"name":"Edit","input_schema":{"type":"object"}}]}`
	claudeAgain = `{"model":"claude-opus-5-5","max_tokens":128000,"stream":false,` +
		`"metadata":{"user_id":"{\"session_id\":\"0f0248f9-b2ac-4f03-989d-4a01f80d78a7\"}"},` +
		`"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.341.d89; cc_entrypoint=sdk-cli;"},` +
		`{"type":"text","text":"You are Claude Code, Anthropic's official CLI for Claude, running within the Claude Agent SDK."},` +
		`{"type":"text","text":"# Environment\n - Primary working directory: /work/folder","cache_control":{"type":"ephemeral"}}],` +
		`"messages":[{"role":"user","content":[{"type":"text","text":"measure the haiku latency"}]},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"tu1","name":"Bash","input":{"command":"claude -p \"Reply with the single word OK.\" --model haiku"}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu1","content":"OK"}]}],` +
		`"tools":[{"name":"Bash","input_schema":{"type":"object"}},{"name":"Edit","input_schema":{"type":"object"}},{"name":"mcp__agentbus__call_api","input_schema":{"type":"object"}}]}`
	claudeOther = `{"model":"claude-haiku-5-5","max_tokens":128000,"stream":false,` +
		`"metadata":{"user_id":"{\"session_id\":\"f34dbb3d-ef8f-462d-afbc-dfc6b09e3e70\"}"},` +
		`"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.341.5b6; cc_entrypoint=sdk-cli;"},` +
		`{"type":"text","text":"You are a Claude agent, built on Anthropic's Claude Agent SDK.","cache_control":{"type":"ephemeral","ttl":"1h"}},` +
		`{"type":"text","text":"# Environment\n - Primary working directory: /tmp/turn","cache_control":{"type":"ephemeral","ttl":"1h"}}],` +
		`"messages":[{"role":"user","content":[{"type":"text","text":"Reply with the single word OK."}]}],` +
		`"tools":[{"name":"Agent","input_schema":{"type":"object"}},{"name":"Bash","input_schema":{"type":"object"}}]}`
)

var lineCases = []lineCase{
	{
		name: "claude", a: anthropic.Adapter{}, path: "/v1/messages?beta=true",
		prompt: "measure the haiku latency", main: claudeMain, again: claudeAgain, other: claudeOther,
		reply:   `{"id":"m","type":"message","role":"assistant","model":"claude-haiku-5-5","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":2,"output_tokens":3}}`,
		replyCT: "application/json",
	},
	// codex-cli 0.164.0 sends the same instructions from every process and
	// names its thread in prompt_cache_key; a codex exec the agent's shell
	// runs starts a thread of its own. The rule's shape in this format, not
	// a call seen on the wire.
	{
		name: "codex", a: openai.Adapter{}, path: "/backend-api/codex/responses", prompt: "measure it",
		main:    `{"model":"gpt-6.1-sol","instructions":"You are Codex.","prompt_cache_key":"019b2c1e-0000-7000-8000-00000000main","tools":[{"type":"function","name":"exec","parameters":{"type":"object"}}],"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"measure it"}]}]}`,
		again:   `{"model":"gpt-6.1-sol","instructions":"You are Codex.","prompt_cache_key":"019b2c1e-0000-7000-8000-00000000main","tools":[{"type":"function","name":"exec","parameters":{"type":"object"}},{"type":"function","name":"apply_patch","parameters":{"type":"object"}}],"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"measure it"}]},{"type":"function_call","call_id":"c1","name":"exec","arguments":"{}"},{"type":"function_call_output","call_id":"c1","output":"OK"}]}`,
		other:   `{"model":"gpt-6.1-sol","instructions":"You are Codex.","prompt_cache_key":"019b2c1e-0000-7000-8000-0000000other","tools":[{"type":"function","name":"exec","parameters":{"type":"object"}}],"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"Reply with the single word OK."}]}]}`,
		reply:   `{"model":"gpt-6.1-sol","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}],"usage":{"input_tokens":5,"output_tokens":1}}`,
		replyCT: "application/json",
	},
	// OpenCode puts its system prompt, with the folder it runs in, first in
	// messages; an opencode run the agent's shell starts has its own. The
	// rule's shape in this format, not a call seen on the wire.
	{
		name: "opencode", a: chatcompletions.Adapter{}, path: "/v1/chat/completions", prompt: "measure it",
		main:    `{"model":"deepseek/deepseek-v4.1-flash","tools":[{"type":"function","function":{"name":"shell","parameters":{"type":"object"}}}],"messages":[{"role":"system","content":"You are opencode. Working directory: /work/folder"},{"role":"user","content":"measure it"}],"stream":false}`,
		again:   `{"model":"deepseek/deepseek-v4.1-flash","tools":[{"type":"function","function":{"name":"shell","parameters":{"type":"object"}}},{"type":"function","function":{"name":"edit","parameters":{"type":"object"}}}],"messages":[{"role":"system","content":"You are opencode. Working directory: /work/folder"},{"role":"user","content":"measure it"},{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"shell","arguments":"{}"}}]},{"role":"tool","tool_call_id":"c1","content":"OK"}],"stream":false}`,
		other:   `{"model":"deepseek/deepseek-v4.1-flash","tools":[{"type":"function","function":{"name":"shell","parameters":{"type":"object"}}}],"messages":[{"role":"system","content":"You are opencode. Working directory: /tmp/turn"},{"role":"user","content":"Reply with the single word OK."}],"stream":false}`,
		reply:   `{"id":"c","object":"chat.completion","model":"deepseek/deepseek-v4.1-flash","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2}}`,
		replyCT: "application/json",
	},
	{
		name: "agy", a: gemini.Adapter{}, path: "/v1internal:generateContent", prompt: "measure it",
		main:    `{"model":"gemini-4-hydrogen-high","project":"p","request":{"systemInstruction":{"role":"user","parts":[{"text":"You are Antigravity. /work/folder"}]},"tools":[{"functionDeclarations":[{"name":"run_command"}]}],"contents":[{"role":"user","parts":[{"text":"measure it"}]}]}}`,
		again:   `{"model":"gemini-4-hydrogen-high","project":"p","request":{"systemInstruction":{"role":"user","parts":[{"text":"You are Antigravity. /work/folder"}]},"tools":[{"functionDeclarations":[{"name":"run_command"},{"name":"view_file"}]}],"contents":[{"role":"user","parts":[{"text":"measure it"}]},{"role":"model","parts":[{"functionCall":{"name":"run_command","args":{}}}]},{"role":"user","parts":[{"functionResponse":{"name":"run_command","response":{"output":"OK"}}}]}]}}`,
		other:   `{"model":"gemini-4-hydrogen-high","project":"p","request":{"systemInstruction":{"role":"user","parts":[{"text":"You are Antigravity. /tmp/turn"}]},"tools":[{"functionDeclarations":[{"name":"run_command"}]}],"contents":[{"role":"user","parts":[{"text":"Reply with the single word OK."}]}]}}`,
		reply:   `{"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"OK"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1}}}`,
		replyCT: "application/json",
	},
}

// A call of another program on the turn's gateway, which offers tools under
// a system prompt of its own, is a side call: recorded on its turn with side
// on every event and its cost, sent on, never a turn.completed. The agent's
// own calls before and after it are not marked, though their tools and cache
// markers move, and the last still ends the turn. The same request first on
// a turn of its own is that turn's line.
func TestOtherProgramsCallIsMarkedAndEndsNoTurn(t *testing.T) {
	for _, tc := range lineCases {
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
			const turn, next = "t_1111111111111111", "t_2222222222222222"
			g.SetPrompts(promptsOf(map[string]string{turn: tc.prompt, next: otherPrompt}))
			gw := httptest.NewServer(g)
			defer gw.Close()
			post := func(turn, body string) []event.Event {
				t.Helper()
				before := len(mem.Events())
				resp, err := rawClient().Post(gw.URL+"/s/s1/t/"+turn+tc.path, "application/json", strings.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				io.ReadAll(resp.Body)
				resp.Body.Close()
				settled(t, g, "s1", turn)
				return mem.Events()[before:]
			}
			own := func(name string, evs []event.Event) {
				t.Helper()
				ended := false
				for _, e := range evs {
					ended = ended || e.Kind == event.TurnCompleted
					if e.Side {
						t.Errorf("the agent's %s call's %s is marked side", name, e.Kind)
					}
				}
				if !ended {
					t.Errorf("the agent's %s call, which ended with a stop, recorded no turn.completed", name)
				}
			}

			own("first", post(turn, tc.main))
			other := post(turn, tc.other)
			kinds := map[event.Kind]bool{}
			for _, e := range other {
				kinds[e.Kind] = true
				if !e.Side || e.Turn != turn {
					t.Errorf("the other program's %s: side %v turn %q, want side on turn %s", e.Kind, e.Side, e.Turn, turn)
				}
				if e.Kind == event.ModelResponded && e.Usage == nil {
					t.Error("the other program's model.responded has no usage: its cost is not recorded")
				}
			}
			if !kinds[event.ModelRequested] || !kinds[event.ModelResponded] {
				t.Errorf("the other program's events = %v, want model.requested and model.responded", kinds)
			}
			if kinds[event.TurnCompleted] {
				t.Error("the other program's reply ended the turn: turn.completed recorded")
			}
			mu.Lock()
			if len(got) != 2 || got[1] != tc.other {
				t.Errorf("the vendor got %q, want the other program's call as it sent it", got)
			}
			mu.Unlock()
			own("next", post(turn, tc.again))
			own("first, on a turn of its own", post(next, tc.other))
		})
	}
}

// A turn's line outlasts the gateway's bound while the turn runs with no
// call open, as while its shell runs a claude -p: at the bound the oldest
// lines go, never the newest, so the other program's call is still marked
// side. EndTurn lets a turn's line go once its run has ended. CodeRabbit,
// 2026-12-17. (A line let go is fixed again by the agent's next call:
// TestLineLetGoIsFixedAgainByThePrompt.)
func TestTurnLineKeptAtTheBoundAndEndedWithTheRun(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, lineCases[0].reply)
	}))
	defer upstream.Close()
	u, _ := url.Parse(upstream.URL)
	mem := &event.Memory{}
	g := New(u, anthropic.Adapter{}, mem)
	g.SetPrompts(func(string, string) (string, bool) { return lineCases[0].prompt, true })
	gw := httptest.NewServer(g)
	defer gw.Close()
	post := func(turn, body string) []event.Event {
		t.Helper()
		before := len(mem.Events())
		resp, err := rawClient().Post(gw.URL+"/s/s1/t/"+turn+"/v1/messages?beta=true", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		io.ReadAll(resp.Body)
		resp.Body.Close()
		settled(t, g, "s1", turn)
		return mem.Events()[before:]
	}
	sided := func(evs []event.Event) bool {
		for _, e := range evs {
			if e.Kind == event.ModelRequested {
				return e.Side
			}
		}
		t.Fatal("no model.requested")
		return false
	}

	// Turns whose end never reached the gateway, older than this one.
	g.openMu.Lock()
	for i := 0; i < maxLines-1; i++ {
		g.lineSeq++
		g.lines[turnKey{"s0", fmt.Sprintf("t_%016x", i)}] = turnLine{seq: g.lineSeq}
	}
	g.openMu.Unlock()
	const turn = "t_3333333333333333"
	post(turn, claudeMain)
	post("t_4444444444444444", claudeMain) // reaches the bound
	g.openMu.Lock()
	n := len(g.lines)
	g.openMu.Unlock()
	if n >= maxLines {
		t.Fatalf("%d lines kept, want the oldest let go at the bound of %d", n, maxLines)
	}
	if !sided(post(turn, claudeOther)) {
		t.Error("the other program's call after the bound was not marked side: the running turn's line was let go")
	}

	g.EndTurn("s1", turn)
	g.openMu.Lock()
	_, kept := g.lines[turnKey{"s1", turn}]
	g.openMu.Unlock()
	if kept {
		t.Error("after EndTurn the turn's line is still kept")
	}
}

// Control's relay sees a replayed Claude turn's requests as the runner sent
// them on: own replay puts the earlier turn's billing header on the agent's
// requests (replay withHeader), but a compacted one goes on with the current
// process's (claude passOn). Both are the agent's own line: neither is
// marked, and the last still ends the turn. Codex review, 2026-12-17.
func TestBillingHeaderIsNotTheLine(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, lineCases[0].reply)
	}))
	defer upstream.Close()
	u, _ := url.Parse(upstream.URL)
	mem := &event.Memory{}
	g := New(u, anthropic.Adapter{}, mem)
	g.SetPrompts(func(string, string) (string, bool) { return lineCases[0].prompt, true })
	gw := httptest.NewServer(g)
	defer gw.Close()
	const turn = "t_5555555555555555"
	compacted := strings.Replace(claudeAgain, "cc_version=2.1.341.d89", "cc_version=2.1.341.a07", 1)
	for _, body := range []string{claudeMain, compacted} {
		resp, err := rawClient().Post(gw.URL+"/s/s1/t/"+turn+"/v1/messages?beta=true", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		io.ReadAll(resp.Body)
		resp.Body.Close()
		settled(t, g, "s1", turn)
	}
	ended := 0
	for _, e := range mem.Events() {
		if e.Side {
			t.Errorf("the agent's own %s is marked side", e.Kind)
		}
		if e.Kind == event.TurnCompleted {
			ended++
		}
	}
	if ended != 2 {
		t.Errorf("%d turn.completed, want one for each of the agent's calls", ended)
	}
}
