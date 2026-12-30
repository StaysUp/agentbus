//go:build integration

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/packages/packagestest"
)

// messagesStream is a streamed Anthropic reply with one tool call, or with
// one piece of text when tool is empty.
func messagesStream(id, tool, input string) string {
	block, delta, stop := `{"type":"text","text":""}`, `{"type":"text_delta","text":"done"}`, "end_turn"
	if tool != "" {
		in, _ := json.Marshal(input)
		block = `{"type":"tool_use","id":"` + id + `","name":"` + tool + `","input":{}}`
		delta, stop = `{"type":"input_json_delta","partial_json":`+string(in)+`}`, "tool_use"
	}
	var b strings.Builder
	for _, e := range [][2]string{
		{"message_start", `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-x","content":[],"stop_reason":null,"usage":{"input_tokens":5,"output_tokens":1}}}`},
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":` + block + `}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":` + delta + `}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"` + stop + `"},"usage":{"output_tokens":9}}`},
		{"message_stop", `{"type":"message_stop"}`},
	} {
		fmt.Fprintf(&b, "event: %s\ndata: %s\n\n", e[0], e[1])
	}
	return b.String()
}

// The tool a refusal names is in the turn's own tool list under that very name,
// loaded, so the agent calls it at once: a real Claude Code, in the test's home
// and on a made-up login, on a separate runner, with this test as the model. The
// model asks for a background command, reads the refusal, and calls a tool a
// refusal can name with no search before it.
//
// Claude Code is the one harness with replacements. Another one that gets some
// needs its own such test, and fails here until it has it.
func TestRefusalNamesAToolTheAgentHas(t *testing.T) {
	t.Parallel()
	for _, h := range harness.All() {
		if i := h.Info(); len(i.Replacements) > 0 && i.Name != "claude" {
			t.Errorf("%s has replacements and no test of the name its refusals give", i.Name)
		}
	}
	real, err := exec.LookPath("claude")
	if err != nil {
		t.Skip("claude is not on PATH")
	}
	bin := t.TempDir()
	if err := os.Symlink(real, filepath.Join(bin, "claude")); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var sent []string // the turn's own requests, those with tools
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if !strings.HasSuffix(r.URL.Path, "/messages") {
			http.NotFound(w, r)
			return
		}
		n := 0
		if strings.Contains(string(b), `"name":"Bash"`) {
			mu.Lock()
			sent = append(sent, string(b))
			n = len(sent)
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "text/event-stream")
		switch n {
		case 1:
			io.WriteString(w, messagesStream("toolu_1", "Bash", `{"command":"sleep 1","description":"wait","run_in_background":true}`))
		case 2:
			io.WriteString(w, messagesStream("toolu_2", "mcp__agentbus__call_api", `{"method":"GET","path":"/api/v0/agents"}`))
		default:
			io.WriteString(w, messagesStream("", "", ""))
		}
	}))
	t.Cleanup(vendor.Close)

	folder := t.TempDir()
	x := startServerEnv(t, []string{"AGENTBUS_TEST_UPSTREAM=" + vendor.URL}, "claude")
	// The proxy is a closed port: Claude Code calls some hosts of its vendor
	// past the gateway, and nothing of a test may leave the machine.
	// ENABLE_TOOL_SEARCH: as on a plan, Claude Code leaves a server's tools out
	// of its list until the model searches, but for those marked as always
	// loaded. An OpenRouter key would turn that off (WireOpenRouter).
	x.setAgentEnv("PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "ENABLE_TOOL_SEARCH=true",
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "HTTPS_PROXY=http://127.0.0.1:1", "HTTP_PROXY=http://127.0.0.1:1", "NO_PROXY=127.0.0.1,localhost")
	x.addRunner("far", folder)
	fs := x.folders()
	code, raw := x.post("/api/v0/agents", packagestest.Fields(map[string]any{"home": "person", "mode": "direct", "box": "none",
		"name": "Runner", "harness": "claude", "access": "subscription"}))
	var ag struct{ ID string }
	if code/100 != 2 || json.Unmarshal(raw, &ag) != nil {
		t.Fatalf("the agent: %d %s", code, raw)
	}
	code, st := x.startTurnX(map[string]any{"agent": ag.ID, "folder_ref": fs[0].Ref, "machine": fs[0].Machine, "prompt": "start it"})
	if code/100 != 2 || st.Turn == "" {
		t.Fatalf("start: %d %+v", code, st)
	}
	waitFor(t, "the turn to end", func() bool { return hasKind(x.recordKinds(st.Session), "run.ended") })

	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 3 {
		_, end := x.get("/api/v0/turns/" + st.Turn)
		t.Fatalf("the model got %d requests, want 3: %s", len(sent), end)
	}
	loaded := loadedTools(t, sent[1])
	refusal := toolResult(t, sent[1], "toolu_1")
	t.Logf("the refusal: %s", refusal)
	t.Logf("loaded: %v", loaded)
	if strings.ContainsAny(refusal, "\r\n") || !strings.Contains(refusal, "run_command") {
		t.Errorf("the refusal is not one line that names run_command: %q", refusal)
	}
	if slices.Contains(loaded, "mcp__agentbus__read_api") {
		t.Error("a tool with no mark is loaded too, so the test shows nothing about the mark")
	}
	reName := regexp.MustCompile(`[A-Za-z0-9_-]*(run_command|ask_agent|call_api)`)
	h, _ := harness.Get("claude")
	texts := []string{refusal}
	for _, r := range h.Info().Replacements {
		texts = append(texts, r.Why)
	}
	for _, text := range texts {
		names := reName.FindAllString(text, -1)
		if len(names) != 1 || !slices.Contains(loaded, names[0]) {
			t.Errorf("%q names %q, want one tool of the turn's own list", text, names)
		}
	}
	if got := toolResult(t, sent[2], "toolu_2"); !strings.Contains(got, ag.ID) {
		t.Errorf("the named tool, called with no search before it, answered: %s", got)
	}
}

// loadedTools are the names of a request's tools the model can call at once.
func loadedTools(t *testing.T, body string) (names []string) {
	t.Helper()
	var b struct {
		Tools []struct {
			Name  string
			Defer bool `json:"defer_loading"`
		}
	}
	if err := json.Unmarshal([]byte(body), &b); err != nil {
		t.Fatal(err)
	}
	for _, x := range b.Tools {
		if !x.Defer {
			names = append(names, x.Name)
		}
	}
	return names
}

// toolResult is the text the model reads as the output of call id.
func toolResult(t *testing.T, body, id string) string {
	t.Helper()
	var b struct {
		Messages []struct{ Content json.RawMessage }
	}
	if err := json.Unmarshal([]byte(body), &b); err != nil {
		t.Fatal(err)
	}
	for _, m := range b.Messages {
		var blocks []struct {
			ID      string `json:"tool_use_id"`
			Content json.RawMessage
		}
		if json.Unmarshal(m.Content, &blocks) != nil {
			continue
		}
		for _, c := range blocks {
			if c.ID == id {
				var s string
				if json.Unmarshal(c.Content, &s) == nil {
					return s
				}
				return string(c.Content)
			}
		}
	}
	t.Fatalf("no result of call %s", id)
	return ""
}
