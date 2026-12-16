package replay

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/staysup/agentbus/adapter"
	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/adapter/openai"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/gateway"
)

// refusedGateway is a gateway in front of a vendor that answers every call
// with reply, replaying through rw. sent gives what the vendor got.
func refusedGateway(t *testing.T, a adapter.Adapter, rw gateway.Rewriter, reply string) (send func(path, body string), sent func() []string) {
	t.Helper()
	var mu sync.Mutex
	var got []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, string(b))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, reply)
	}))
	t.Cleanup(up.Close)
	u, _ := url.Parse(up.URL)
	g := gateway.New(u, a, &event.Memory{})
	g.SetRewriter(rw)
	srv := httptest.NewServer(g)
	t.Cleanup(func() { srv.Close(); g.Close() })
	client := &http.Client{Transport: &http.Transport{}}
	send = func(path, body string) {
		t.Helper()
		resp, err := client.Post(srv.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("status %d: %s", resp.StatusCode, b)
		}
	}
	sent = func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), got...)
	}
	return send, sent
}

// A Claude Code request after a guard refusal is still the turn's main
// thread: the gateway puts the refused call's name back without touching the
// system prompt, so the request gets the earlier turn's history like every
// other request of the turn (#247).
func TestRefusalKeepsClaudeMainThread(t *testing.T) {
	_, r := twoTurns(t)
	send, sent := refusedGateway(t, anthropic.Adapter{}, r,
		`{"id":"m","type":"message","role":"assistant","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`)
	send("/s/s/t/t2/v1/messages", t2First("which word?"))
	refused := strings.Replace(t2Loop, `"name":"Bash","input":{},"caller"`, `"name":"`+gateway.RefusedPrefix+`Bash","input":{},"caller"`, 1)
	if refused == t2Loop {
		t.Fatal("the fixture names no Bash call to refuse")
	}
	send("/s/s/t/t2/v1/messages", refused)
	got := sent()
	if len(got) != 2 {
		t.Fatalf("the vendor got %d requests, want 2", len(got))
	}
	for i, b := range got {
		if !strings.Contains(b, "remember the word kiwi") {
			t.Errorf("request %d went without turn 1's history: %s", i+1, b)
		}
	}
	if field2(t, []byte(got[1]), "system") != field2(t, []byte(t2Loop), "system") {
		t.Errorf("system prompt changed: %s", field2(t, []byte(got[1]), "system"))
	}
	if strings.Contains(got[1], gateway.RefusedPrefix) || !strings.Contains(got[1], `{"type":"tool_use","id":"toolu_2","name":"Bash","input":{},"caller":{"type":"direct"}`) {
		t.Errorf("the refused call is not back under its name, as sent: %s", got[1])
	}
}

// A codex request after a guard refusal keeps its context items byte for
// byte, so replay drops them as the history's own, and the refused call is
// the one item that changed (#247).
func TestRefusalKeepsCodexContext(t *testing.T) {
	_, r := codexTwoTurns(t)
	send, sent := refusedGateway(t, openai.Adapter{}, r,
		`{"id":"resp_x","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":1,"output_tokens":1}}`)
	const path = "/s/s/t/t2/backend-api/codex/responses"
	send(path, codexReq(thread2, append(context("b", "read-only"), prompt("b", p2))...))
	refusedCall := strings.Replace(toolCall2, `"name":"exec"`, `"name":"`+gateway.RefusedPrefix+`exec"`, 1)
	send(path, codexReq(thread2, append(context("b", "read-only"), prompt("b", p2), refusedCall, toolOut2)...))
	got := sent()
	if len(got) != 2 {
		t.Fatalf("the vendor got %d requests, want 2", len(got))
	}
	in := inputOf(t, []byte(got[1]))
	history := append(append(context("a", "read-only"), prompt("a", p1), reasoning1, answer1), prompt("b", p2), toolCall2)
	if len(in) != len(history)+1 {
		t.Fatalf("input has %d items, want %d:\n%s", len(in), len(history)+1, strings.Join(in, "\n"))
	}
	eqItems(t, "input", in[:len(history)], history)
	out := in[len(history)]
	if !strings.HasPrefix(out, `{"type":"custom_tool_call_output","id":"ctco_2","call_id":"call_2","output":"Refused by the AgentBus gateway`) {
		t.Errorf("the refused call's output: %s", out)
	}
}
