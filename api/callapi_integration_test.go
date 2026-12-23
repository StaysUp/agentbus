//go:build integration

package api

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/testwait"
)

// The gate decides a call by its method: a GET runs with no rule, while a
// write with no rule falls to the catch-alls and then to Ask. A rule naming
// the tool and a method (call_api:POST) wins over one naming the tool alone,
// which wins over the catch-alls; the record names the call by tool and
// method, so "always allow" on its card allows that method only.
func TestCallAPIGateByMethod(t *testing.T) {
	t.Parallel()
	noCatchAll := func(p *settings.Policy) {
		p.Allow = slices.DeleteFunc(p.Allow, func(s string) bool { return s == "tool:*" })
	}
	// No rule names it, and no catch-all: a read runs, a write is held.
	e := toolGateEnv(t, 5*time.Second, 0, noCatchAll)
	if v := callAPI(t, e, mcpWriteTok, "GET", "/api/v0/turns", ""); dig(v, "result", "isError") == true {
		t.Errorf("a read was held or refused: %v", v)
	}
	done := make(chan map[string]any, 1)
	go func() { done <- callAPI(t, e, mcpWriteTok, "POST", "/api/v0/sessions", `{}`) }()
	id := waitForApproval(t, e)
	if rule := approvalRule(t, e, id); rule != "tool:call_api:POST" {
		t.Errorf("the held write's rule is %q, want tool:call_api:POST", rule)
	}
	answerApproval(t, e, id, "once")
	// Allowed, it reaches its route, which answers as over HTTP.
	if v := testwait.Recv(t, "the held write to be released", done); callStatus(t, v) != direct(t, e, mcpWriteTok, "POST", "/api/v0/sessions", `{}`) {
		t.Errorf("the allowed write: %v", v)
	}

	// Forbid on the method refuses the write at once and records it; a read
	// still runs.
	e = toolGateEnv(t, 50*time.Millisecond, 0, func(p *settings.Policy) { p.Forbid = append(p.Forbid, "tool:call_api:POST") })
	if v := callAPI(t, e, mcpWriteTok, "POST", "/api/v0/sessions", `{}`); dig(v, "result", "isError") != true || !strings.Contains(resultText(v), "Forbid rule") {
		t.Errorf("a forbidden write: %v", v)
	}
	if !hasEvent(t, e, event.ToolRefused, "call_api:POST") {
		t.Error("no tool.refused recorded for the forbidden write")
	}
	if v := callAPI(t, e, mcpWriteTok, "GET", "/api/v0/turns", ""); dig(v, "result", "isError") == true {
		t.Errorf("a read under a forbidden write: %v", v)
	}

	// A rule naming the tool alone covers every method, reads too.
	e = toolGateEnv(t, 50*time.Millisecond, 0, func(p *settings.Policy) { p.Forbid = append(p.Forbid, "call_api") })
	if v := callAPI(t, e, mcpWriteTok, "GET", "/api/v0/turns", ""); dig(v, "result", "isError") != true || !strings.Contains(resultText(v), "Forbid rule") {
		t.Errorf("a read under a forbidden tool: %v", v)
	}

	// The method's rule wins over the tool's.
	e = toolGateEnv(t, 50*time.Millisecond, 0, func(p *settings.Policy) {
		p.Ask = append(p.Ask, "call_api")
		p.Allow = append(p.Allow, "call_api:GET")
	})
	if v := callAPI(t, e, mcpWriteTok, "GET", "/api/v0/turns", ""); dig(v, "result", "isError") == true {
		t.Errorf("an allowed read under an asked tool: %v", v)
	}
	if v := callAPI(t, e, mcpWriteTok, "POST", "/api/v0/sessions", `{}`); !strings.Contains(resultText(v), "no one answered") {
		t.Errorf("a write under an asked tool was not held: %v", v)
	}
}

func TestCallAPICutUsesEventCursorHint(t *testing.T) {
	t.Parallel()
	e := mcpEnv(t)
	data, err := json.Marshal(map[string]string{"payload": strings.Repeat("x", maxCallReply)})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := e.store.Append(event.Event{
		ID: fmt.Sprintf("evt-%d", time.Now().UnixNano()), Kind: "x.test.large", Session: "s1", Time: time.Now(), Data: data,
	}); err != nil || !ok {
		t.Fatalf("append large event: ok=%v err=%v", ok, err)
	}
	got := resultText(callAPI(t, e, mcpWriteTok, "GET", "/api/v0/sessions/s1/events?limit=1", ""))
	if !strings.Contains(got, "next_after as ?store=...&after=...&limit=....") {
		t.Fatalf("event reply lacks its actual cursor hint: %q", got[max(0, len(got)-240):])
	}
	if !strings.Contains(got, "Call again with from ") {
		t.Fatalf("event reply lacks byte continuation: %q", got[max(0, len(got)-240):])
	}
}
