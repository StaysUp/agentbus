//go:build integration

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

// xCompactionPrompt reads the shared Claude Code compaction summary prompt:
// the prompt Claude Code 2.1.358 sent to a local fake API on 2026-12-26
// (2.1.341 sent the same text).
func xCompactionPrompt(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../testdata/compaction-summary-prompt.txt")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// xCompactionSummaryBody is Claude Code's compaction summary request: the
// conversation so far (with the turn's prompt and Claude Code's system
// message), the main system prompt and tools, and the summary prompt appended
// as the last user message.
func xCompactionSummaryBody(t *testing.T) string {
	t.Helper()
	summary, _ := json.Marshal(xCompactionPrompt(t))
	return `{"model":"claude-sonnet-5-5","max_tokens":8192,"stream":false,` +
		`"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.341; cc_entrypoint=sdk-cli;"},` +
		`{"type":"text","text":"You are a Claude agent."}],` +
		`"messages":[{"role":"user","content":[{"type":"text","text":"@PROMPT@"}]},` + xEnv +
		`,{"role":"assistant","content":[{"type":"text","text":"Working on it."}]},` +
		`{"role":"user","content":[{"type":"text","text":` + string(summary) + `}]}],` +
		`"tools":[{"name":"Bash","input_schema":{"type":"object"}}]}`
}

const xCompactionSummaryReply = `{"id":"m_summary","type":"message","role":"assistant","model":"claude-sonnet-5-5",` +
	`"content":[{"type":"text","text":"CONFIDENTIAL-SUMMARY"}],` +
	`"stop_reason":"end_turn","usage":{"input_tokens":1200,"output_tokens":300}}`

// A compaction summary across processes: control (agentbus server) and a
// runner (agentbus runner) are separate processes. The summary offers tools
// and carries the conversation and the main system prompt, before and after
// the agent's own call. Control's record marks every summary event side and
// compaction_summary, with neither summary ending the turn or becoming its
// reply; the summary requests reach the vendor byte for byte, and the next
// turn's history carries the agent's reply, never the summary.
func TestXProcCompactionSummaryIsASideCall(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	var mu sync.Mutex
	var bodies []string
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		if strings.Contains(string(b), "CRITICAL: Respond with TEXT ONLY.") {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, xCompactionSummaryReply)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, streamedReply)
	}))
	t.Cleanup(vendor.Close)
	x := startServerUpstream(t, vendor.URL, "claude")
	summary := xCompactionSummaryBody(t)
	byPrompt, _ := json.Marshal(map[string][]string{
		"turn one": {summary, xFresh(), summary},
		"*":        {xFresh()},
	})
	x.setAgentEnv("ABTEST_FAKE_BODIES=" + string(byPrompt))
	x.addRunner("far", folder)
	fs := x.folders()
	session := x.runTurns(fs[0].Ref, fs[0].Machine, "turn one", "turn two")

	q, _ := json.Marshal("turn one")
	wantSummary := strings.ReplaceAll(summary, "@PROMPT@", string(q[1:len(q)-1]))
	mu.Lock()
	gotBodies := append([]string(nil), bodies...)
	mu.Unlock()
	summaryCalls := 0
	nextTurn := ""
	for _, b := range gotBodies {
		if strings.Contains(b, "CRITICAL: Respond with TEXT ONLY.") {
			summaryCalls++
			if b != wantSummary {
				t.Errorf("the summary request did not reach the vendor as sent:\ngot  %s\nwant %s", b, wantSummary)
			}
		}
		if strings.Contains(b, "turn two") {
			nextTurn = b
		}
	}
	if summaryCalls != 2 {
		t.Fatalf("the vendor got %d summary calls, want 2", summaryCalls)
	}
	if nextTurn == "" {
		t.Fatal("turn two reached no vendor")
	}
	if strings.Contains(nextTurn, "CONFIDENTIAL-SUMMARY") || strings.Contains(nextTurn, "compacted its context") || !strings.Contains(nextTurn, "Noted: kiwi.") {
		t.Errorf("turn two's history carries the summary or lacks the agent's reply:\n%s", nextTurn)
	}

	code, b := x.get("/api/v0/sessions/" + session + "/events")
	var page struct {
		Events []struct {
			Kind              string `json:"kind"`
			Exchange          string `json:"exchange"`
			Turn              string `json:"turn"`
			Model             string `json:"model"`
			Side              bool   `json:"side"`
			CompactionSummary bool   `json:"compaction_summary"`
		} `json:"events"`
	}
	if code != 200 || json.Unmarshal(b, &page) != nil {
		t.Fatalf("GET events: %d %s", code, b)
	}
	summaryEx := map[string]bool{}
	for _, e := range page.Events {
		if e.Kind == "model.requested" && e.Model == "claude-sonnet-5-5" {
			summaryEx[e.Exchange] = true
		}
	}
	if len(summaryEx) != 2 {
		t.Fatalf("control's record holds %d summary exchanges, want 2: %s", len(summaryEx), b)
	}
	seen := map[string]map[string]bool{}
	summaryTurns := map[string]bool{}
	requests := map[string]int{}
	completed := map[string]int{}
	for _, e := range page.Events {
		if e.Kind == "turn.completed" {
			completed[e.Turn]++
		}
		if e.Kind == "model.requested" {
			requests[e.Turn]++
		}
		if summaryEx[e.Exchange] {
			if !e.Side || !e.CompactionSummary {
				t.Errorf("the summary call's %s is side %v compaction_summary %v", e.Kind, e.Side, e.CompactionSummary)
			}
			summaryTurns[e.Turn] = true
			if seen[e.Exchange] == nil {
				seen[e.Exchange] = map[string]bool{}
			}
			seen[e.Exchange][e.Kind] = true
			continue
		}
		if e.Side || e.CompactionSummary {
			t.Errorf("the agent's %s on exchange %q is side %v compaction_summary %v", e.Kind, e.Exchange, e.Side, e.CompactionSummary)
		}
	}
	for ex, kinds := range seen {
		if !kinds["model.requested"] || !kinds["model.responded"] {
			t.Errorf("summary exchange %s recorded %v, want model.requested and model.responded", ex, kinds)
		}
	}

	code, b = x.get("/api/v0/turns?session=" + session)
	var list struct {
		Turns []struct {
			ID         string `json:"id"`
			Model      string `json:"model"`
			ModelCalls int    `json:"model_calls"`
		} `json:"turns"`
	}
	if code != 200 || json.Unmarshal(b, &list) != nil || len(list.Turns) != 2 {
		t.Fatalf("GET turns: %d %s", code, b)
	}
	// Find each turn by its prompt, then check its calls, its reply, and its
	// share of the recorded events. Neither a turn's reply check nor the
	// association of the summary calls with the first turn depends on the
	// call counts matching.
	turnID := map[string]string{}
	calls := map[string]int{}
	for _, tr := range list.Turns {
		if tr.Model != "claude-x" {
			t.Errorf("turn %s model %q, want the agent's claude-x", tr.ID, tr.Model)
		}
		code, b = x.get("/api/v0/turns/" + tr.ID)
		var one struct {
			Turn struct {
				Prompt  string `json:"prompt"`
				Reply   string `json:"reply"`
				Replies []struct {
					Text string `json:"text"`
				} `json:"replies"`
			} `json:"turn"`
		}
		if code != 200 || json.Unmarshal(b, &one) != nil {
			t.Fatalf("GET turn %s: %d %s", tr.ID, code, b)
		}
		if _, dup := turnID[one.Turn.Prompt]; dup {
			t.Errorf("two turns have prompt %q", one.Turn.Prompt)
		}
		turnID[one.Turn.Prompt] = tr.ID
		calls[one.Turn.Prompt] = tr.ModelCalls
		if one.Turn.Reply != "Noted: kiwi." || len(one.Turn.Replies) != 1 || one.Turn.Replies[0].Text != "Noted: kiwi." {
			t.Errorf("turn %q (%s) reply %q, replies %+v, want the agent's answer once", one.Turn.Prompt, tr.ID, one.Turn.Reply, one.Turn.Replies)
		}
	}
	first, firstOK := turnID["turn one"]
	second, secondOK := turnID["turn two"]
	if !firstOK || !secondOK {
		t.Fatalf("turns by prompt: %v, want one for %q and one for %q", turnID, "turn one", "turn two")
	}
	if calls["turn one"] != 3 || calls["turn two"] != 1 {
		t.Errorf("model calls per turn: first %d (want 3: two summaries and the agent's), second %d (want 1)", calls["turn one"], calls["turn two"])
	}
	if len(summaryTurns) != 1 || !summaryTurns[first] {
		t.Errorf("summary calls recorded on turns %v, want only the first turn %s", summaryTurns, first)
	}
	if requests[first] != 3 || requests[second] != 1 {
		t.Errorf("model.requested per turn: first %d (want 3), second %d (want 1)", requests[first], requests[second])
	}
	if completed[first] != 1 || completed[second] != 1 {
		t.Errorf("turn.completed per turn: first %d, second %d, want one on each", completed[first], completed[second])
	}
}
