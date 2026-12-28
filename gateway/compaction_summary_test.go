package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/cost"
	"github.com/staysup/agentbus/event"
)

const summaryTurn = "t_c0mpact10n5ummary"

// claudeCompactionPrompt reads Claude Code's compaction summary prompt from
// the shared test fixture: the prompt Claude Code 2.1.358 sent to a local
// fake API on 2026-12-26 (2.1.341 sent the same text).
func claudeCompactionPrompt(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../testdata/compaction-summary-prompt.txt")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// claudeSummaryBody is Claude Code's compaction summary request: it offers the
// tools the main thread has, and carries the conversation (with a tool call
// the guard refused earlier) before the summary prompt as its last user
// message. system is the main system prompt or Claude Code's summary prompt.
func claudeSummaryBody(t *testing.T, system, prompt string) string {
	t.Helper()
	summary := claudeCompactionPrompt(t)
	q := func(s string) string {
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	return `{"model":"claude-sonnet-5-5","max_tokens":8192,"stream":false,` +
		`"metadata":{"user_id":"{\"session_id\":\"same-session\"}"},` +
		`"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.341; cc_entrypoint=sdk-cli;"},` +
		`{"type":"text","text":` + q(system) + `}],` +
		`"messages":[` +
		`{"role":"user","content":[{"type":"text","text":` + q(prompt) + `}]},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"tu_1","name":"AgentBusRefused_Bash","input":{"command":"ls"}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"tu_1","content":"unknown tool"}]},` +
		`{"role":"user","content":[{"type":"text","text":` + q(summary) + `}]}],` +
		`"tools":[{"name":"Bash","input_schema":{"type":"object"}},{"name":"Edit","input_schema":{"type":"object"}}]}`
}

var claudeSummaryReply = `{"id":"m_summary","type":"message","role":"assistant","model":"claude-sonnet-5-5",` +
	`"content":[{"type":"text","text":"<analysis>work</analysis><summary>Conversation so far.</summary>"}],` +
	`"stop_reason":"end_turn","usage":{"input_tokens":1200,"output_tokens":300}}`

// A compaction summary request is a side call on every event, marked
// compaction_summary too, even though it offers tools. It goes on exactly as
// the harness sent it, never to the guard's history fix or the rewriter, ends
// no turn, and keeps its token and cost accounting. It does not fix the turn's
// line: the agent's own call after it is not side.
func TestCompactionSummaryIsASideCallPassedThrough(t *testing.T) {
	var mu sync.Mutex
	var got []string
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, string(b))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, claudeSummaryReply)
	}))
	defer vendor.Close()
	u, _ := url.Parse(vendor.URL)
	mem := &event.Memory{}
	g := New(u, anthropic.Adapter{}, cost.Sink{Table: cost.Default(), Next: mem})
	g.SetPrompts(promptsOf(map[string]string{summaryTurn: "measure the haiku latency"}))
	var muRewrite sync.Mutex
	var rewrites []string
	g.SetRewriter(rewriteFunc(func(_, _ string, b []byte) Rewrite {
		muRewrite.Lock()
		rewrites = append(rewrites, string(b))
		muRewrite.Unlock()
		return Rewrite{}
	}))
	gw := httptest.NewServer(g)
	defer gw.Close()
	post := func(body string) []event.Event {
		t.Helper()
		before := len(mem.Events())
		resp, err := rawClient().Post(gw.URL+"/s/s1/t/"+summaryTurn+"/v1/messages?beta=true", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		io.ReadAll(resp.Body)
		resp.Body.Close()
		settled(t, g, "s1", summaryTurn)
		return mem.Events()[before:]
	}

	summary := claudeSummaryBody(t, "You are a helpful AI assistant tasked with summarizing conversations.", "measure the haiku latency")
	evs := post(summary)
	kinds := map[event.Kind]bool{}
	for _, e := range evs {
		kinds[e.Kind] = true
		if !e.Side || !e.CompactionSummary || e.Probe || e.Turn != summaryTurn {
			t.Errorf("summary call's %s: side %v compaction_summary %v probe %v turn %q", e.Kind, e.Side, e.CompactionSummary, e.Probe, e.Turn)
		}
		if e.Kind == event.ModelRequested && len(e.ToolsOffered) != 2 {
			t.Errorf("summary call offered %v, want both tools", e.ToolsOffered)
		}
		if e.Kind == event.ModelResponded {
			if e.Usage == nil || e.CostUSD == nil || *e.CostUSD <= 0 {
				t.Errorf("summary reply lost its usage or cost: usage %+v cost %v", e.Usage, e.CostUSD)
			}
		}
	}
	if !kinds[event.ModelRequested] || !kinds[event.ModelResponded] {
		t.Errorf("summary call's events = %v, want model.requested and model.responded", kinds)
	}
	if kinds[event.TurnCompleted] {
		t.Error("the summary reply ended the turn")
	}
	if kinds[event.ReplayFailed] {
		t.Error("the summary call reached the rewriter")
	}
	mu.Lock()
	if len(got) != 1 || got[0] != summary {
		t.Errorf("the vendor did not get the summary call as sent:\ngot  %q\nwant %q", got, summary)
	}
	mu.Unlock()
	muRewrite.Lock()
	if len(rewrites) != 0 {
		t.Errorf("the rewriter was asked to change the summary call: %q", rewrites)
	}
	muRewrite.Unlock()

	main := `{"model":"claude-opus-5-5","stream":false,"tools":[{"name":"Bash","input_schema":{"type":"object"}}],` +
		`"system":[{"type":"text","text":"You are a Claude agent."}],"messages":[{"role":"user","content":"measure the haiku latency"}]}`
	mainEvs := post(main)
	ended := false
	for _, e := range mainEvs {
		ended = ended || e.Kind == event.TurnCompleted
		if e.Side || e.CompactionSummary {
			t.Errorf("the agent's own %s is marked side %v compaction_summary %v", e.Kind, e.Side, e.CompactionSummary)
		}
	}
	if !ended {
		t.Error("the agent's own call ended with a stop but recorded no turn.completed")
	}
	muRewrite.Lock()
	if len(rewrites) != 1 || rewrites[0] != main {
		t.Errorf("the rewriter got %q, want only the agent's own call", rewrites)
	}
	muRewrite.Unlock()
	mu.Lock()
	if len(got) != 2 || got[1] != main {
		t.Errorf("the vendor got %q, want the agent's own call", got)
	}
	mu.Unlock()
}

// A summary call's plan usage is marked like its model events, and keeps the
// call's exchange. recordPlans emits its event itself, not through emit.
func TestCompactionSummaryPlanUsageKeepsSideMarkers(t *testing.T) {
	v := newPlanVendor(t, "application/json", claudeSummaryReply)
	do, mem, g := planGateway(t, "up", Signin{Subscription: "claude", Account: "c1"}, anthropic.Adapter{}, v.URL)
	g.SetPrompts(promptsOf(map[string]string{"t_1": "measure the haiku latency"}))
	v.set(claudePlanHeaders("0.69"))

	do("/v1/messages", claudeSummaryBody(t, "You are a helpful AI assistant tasked with summarizing conversations.", "measure the haiku latency"))
	evs := mem.Events()
	plans := plansIn(evs)
	if len(plans) != 1 {
		t.Fatalf("got %d plan.usage events, want 1: %+v", len(plans), evs)
	}
	if plans[0].Exchange == "" {
		t.Errorf("plan.usage lost its exchange: %+v", plans[0])
	}
	for _, e := range evs {
		if !e.Side || !e.CompactionSummary {
			t.Errorf("summary call's %s: side %v compaction_summary %v", e.Kind, e.Side, e.CompactionSummary)
		}
	}
}

// The summary marker reaches control's record through the runner's gateway
// and control's relay: both gateways re-read the request, and both mark every
// event side and compaction_summary, end no turn, and pass the request on as
// sent. The summary request does not fix the runner's line either.
func TestRelayMarksCompactionSummary(t *testing.T) {
	var mu sync.Mutex
	var got []string
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, string(b))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, claudeSummaryReply)
	}))
	defer vendor.Close()
	vu, _ := url.Parse(vendor.URL)
	ctlMem := &event.Memory{}
	ctl := New(vu, anthropic.Adapter{}, cost.Sink{Table: cost.Default(), Next: ctlMem})
	defer ctl.Close()
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctl.ServeRelayed(w, r, Relayed{Session: "s1", Turn: summaryTurn, Exchange: r.Header.Get(ExchangeHeader),
			Path: strings.TrimPrefix(r.URL.Path, "/relay"), Edited: EditedOf(r.Header.Get(EditedHeader)),
			OffLine: OffLineOf(r.Header.Get(LineHeader)),
			Header:  func(h http.Header) { h.Set("Authorization", "Bearer "+secret) }})
	}))
	defer relay.Close()
	ru, _ := url.Parse(relay.URL + "/relay")
	runMem := &event.Memory{}
	run := New(ru, anthropic.Adapter{}, cost.Sink{Table: cost.Default(), Next: runMem})
	defer run.Close()
	run.SendExchange()
	run.SetPrompts(promptsOf(map[string]string{summaryTurn: "measure the haiku latency"}))
	gw := httptest.NewServer(run)
	defer gw.Close()
	post := func(body string) (ctlEvs, runEvs []event.Event) {
		t.Helper()
		cb, rb := len(ctlMem.Events()), len(runMem.Events())
		req, _ := http.NewRequest("POST", gw.URL+"/s/s1/t/"+summaryTurn+"/v1/messages?beta=true", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := rawClient().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.ReadAll(resp.Body)
		resp.Body.Close()
		settled(t, run, "s1", summaryTurn)
		settled(t, ctl, "s1", summaryTurn)
		return ctlMem.Events()[cb:], runMem.Events()[rb:]
	}

	summary := claudeSummaryBody(t, "You are a helpful AI assistant tasked with summarizing conversations.", "measure the haiku latency")
	ctlEvs, runEvs := post(summary)
	for name, evs := range map[string][]event.Event{"control": ctlEvs, "runner": runEvs} {
		seen := map[event.Kind]bool{}
		for _, e := range evs {
			seen[e.Kind] = true
			if !e.Side || !e.CompactionSummary {
				t.Errorf("%s's summary event %s: side %v compaction_summary %v", name, e.Kind, e.Side, e.CompactionSummary)
			}
			if e.Kind == event.TurnCompleted {
				t.Errorf("%s recorded turn.completed for the summary", name)
			}
			if e.Kind == event.ModelResponded && (e.Usage == nil || e.CostUSD == nil || *e.CostUSD <= 0) {
				t.Errorf("%s's summary reply lost its usage or cost: usage %+v cost %v", name, e.Usage, e.CostUSD)
			}
		}
		if !seen[event.ModelRequested] || !seen[event.ModelResponded] {
			t.Errorf("%s's summary events = %v, want model.requested and model.responded", name, seen)
		}
	}

	main := `{"model":"claude-opus-5-5","stream":false,"tools":[{"name":"Bash","input_schema":{"type":"object"}}],` +
		`"system":[{"type":"text","text":"You are a Claude agent."}],"messages":[{"role":"user","content":"measure the haiku latency"}]}`
	ctlEvs, runEvs = post(main)
	for name, evs := range map[string][]event.Event{"control": ctlEvs, "runner": runEvs} {
		for _, e := range evs {
			if e.Side || e.CompactionSummary {
				t.Errorf("%s's agent call %s is marked side %v compaction_summary %v", name, e.Kind, e.Side, e.CompactionSummary)
			}
		}
	}
	ended := false
	for _, e := range runEvs {
		ended = ended || (e.Kind == event.TurnCompleted && !e.Side)
	}
	if !ended {
		t.Error("the agent's own call recorded no turn.completed")
	}
	ctl.openMu.Lock()
	n := len(ctl.lines)
	ctl.openMu.Unlock()
	if n != 0 {
		t.Errorf("control's relay keeps %d lines, want none", n)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 || got[0] != summary || got[1] != main {
		t.Errorf("the vendor got %d calls, want the summary then the agent's call as sent", len(got))
	}
}
