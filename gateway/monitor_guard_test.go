package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/event"
)

// Claude Code's Monitor tool runs a shell command in the background and uses
// the same permission rules as Bash (tools reference, read 2026-11-29), so the
// --allowedTools Bash a turn starts with lets every Monitor command run. The
// guard is the only gate on a turn's shell commands: a Monitor call is decided
// the way a Bash call is.

func toolReply(streamed bool, calls ...[2]string) string {
	if !streamed {
		var blocks []string
		for i, c := range calls {
			blocks = append(blocks, `{"type":"tool_use","id":"toolu_`+string(rune('a'+i))+`","name":`+jsonString(c[0])+`,"input":`+c[1]+`}`)
		}
		return `{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[` + strings.Join(blocks, ",") +
			`],"stop_reason":"tool_use","usage":{"input_tokens":5,"output_tokens":1}}`
	}
	frames := []string{
		`{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[],"stop_reason":null,"usage":{"input_tokens":5,"output_tokens":1}}}`,
	}
	for i, c := range calls {
		idx := string(rune('0' + i))
		frames = append(frames,
			`{"type":"content_block_start","index":`+idx+`,"content_block":{"type":"tool_use","id":"toolu_`+string(rune('a'+i))+`","name":`+jsonString(c[0])+`,"input":{}}}`,
			`{"type":"content_block_delta","index":`+idx+`,"delta":{"type":"input_json_delta","partial_json":`+jsonString(c[1])+`}}`,
			`{"type":"content_block_stop","index":`+idx+`}`)
	}
	frames = append(frames,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":9}}`,
		`{"type":"message_stop"}`)
	return sse(frames...)
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// guardWith runs the guard over a reply with the rules, closes the gateway so
// its events reach the record, and returns what the agent gets and the events.
func guardWith(t *testing.T, reply string, rules Rules) (string, []event.Event) {
	t.Helper()
	mem := &event.Memory{}
	g := New(&url.URL{}, anthropic.Adapter{}, mem)
	b := g.guardReply(context.Background(), &exchange{id: "x1", session: "s1", turn: "t_1"}, rules, nil,
		io.NopCloser(strings.NewReader(reply)), func(error) {})
	raw, _ := io.ReadAll(b)
	b.Close()
	g.Close()
	return string(raw), mem.Events()
}

func count(events []event.Event, kind event.Kind) int {
	n := 0
	for _, e := range events {
		if e.Kind == kind {
			n++
		}
	}
	return n
}

func TestGuardDecidesAShellToolCall(t *testing.T) {
	forbid := Rules{Forbid: []string{"git push"}, Unlisted: Allow}
	ask := Rules{Ask: []string{"git push"}, Unlisted: Allow}
	unlisted := Rules{Allow: []string{"ls"}, Unlisted: Ask}
	for _, tc := range []struct {
		name  string
		tool  string
		input string
		rules Rules
		want  string
	}{
		{"monitor forbid", "Monitor", `{"command":"git push origin main","description":"push","timeout_ms":300000}`, forbid, "refuse"},
		{"monitor forbid with -C", "Monitor", `{"command":"git -C repo push"}`, forbid, "refuse"},
		{"monitor forbid in a chain", "Monitor", `{"command":"ls && git push"}`, forbid, "refuse"},
		{"monitor forbid under env", "Monitor", `{"command":"env CI=1 git push"}`, forbid, "refuse"},
		{"monitor forbid under sudo", "Monitor", `{"command":"sudo git push"}`, forbid, "refuse"},
		{"monitor forbid in sh -c", "Monitor", `{"command":"bash -c 'git push'"}`, forbid, "refuse"},
		{"monitor with a command and a ws", "Monitor", `{"command":"git push","ws":{"url":"wss://example.com"}}`, forbid, "refuse"},
		{"monitor ask", "Monitor", `{"command":"git push"}`, ask, "hold"},
		{"monitor unlisted", "Monitor", `{"command":"make deploy"}`, unlisted, "hold"},
		{"monitor allowed", "Monitor", `{"command":"ls -la"}`, unlisted, "run"},
		{"monitor ws has no command", "Monitor", `{"ws":{"url":"wss://example.com","protocols":["a"]}}`, unlisted, "run"},
		{"monitor with no input", "Monitor", `{}`, unlisted, "run"},
		{"bash forbid", "Bash", `{"command":"git push origin main"}`, forbid, "refuse"},
		{"bash ask", "Bash", `{"command":"git push"}`, ask, "hold"},
		{"bash unlisted", "Bash", `{"command":"make deploy"}`, unlisted, "hold"},
		{"bash allowed", "Bash", `{"command":"ls"}`, unlisted, "run"},
		{"lower case monitor", "monitor", `{"command":"git push"}`, forbid, "run"},
		{"upper case monitor", "MONITOR", `{"command":"git push"}`, forbid, "run"},
		{"monitor with a space", "Monitor ", `{"command":"git push"}`, forbid, "run"},
		{"an MCP tool named Monitor", "mcp__x__Monitor", `{"command":"git push"}`, forbid, "run"},
		{"BashOutput", "BashOutput", `{"command":"git push"}`, forbid, "run"},
		{"PowerShell", "PowerShell", `{"command":"git push"}`, forbid, "run"},
		{"Task", "Task", `{"command":"git push"}`, forbid, "run"},
	} {
		for _, streamed := range []bool{true, false} {
			shape := "unstreamed"
			if streamed {
				shape = "streamed"
			}
			t.Run(tc.name+" "+shape, func(t *testing.T) {
				got, events := guardWith(t, toolReply(streamed, [2]string{tc.tool, tc.input}), tc.rules)
				renamed := strings.Contains(got, RefusedPrefix+tc.tool)
				refused, asked := count(events, event.ToolRefused), count(events, event.ApprovalRequested)
				switch tc.want {
				case "refuse":
					if !renamed || refused != 1 || asked != 0 {
						t.Errorf("want the call refused by a rule: renamed=%v refused=%d asked=%d\n%s", renamed, refused, asked, got)
					}
				case "hold":
					if !renamed || asked != 1 {
						t.Errorf("want the call held for a person: renamed=%v refused=%d asked=%d\n%s", renamed, refused, asked, got)
					}
					for _, e := range events {
						if e.Kind == event.ApprovalRequested && e.ToolName != tc.tool {
							t.Errorf("the approval names tool %q, want %q", e.ToolName, tc.tool)
						}
					}
				case "run":
					if renamed || refused != 0 || asked != 0 || strings.Contains(got, RefusedPrefix) {
						t.Errorf("want the call left alone: renamed=%v refused=%d asked=%d\n%s", renamed, refused, asked, got)
					}
				}
			})
		}
	}
}

func TestGuardRefusesOnlyTheMonitorCallOfAReply(t *testing.T) {
	for _, streamed := range []bool{true, false} {
		got, events := guardWith(t, toolReply(streamed,
			[2]string{"Bash", `{"command":"ls"}`},
			[2]string{"Monitor", `{"command":"git push origin main"}`},
		), Rules{Forbid: []string{"git push"}, Unlisted: Allow})
		if n := strings.Count(got, RefusedPrefix); n != 1 || !strings.Contains(got, RefusedPrefix+"Monitor") {
			t.Errorf("streamed=%v: want one rename, of Monitor:\n%s", streamed, got)
		}
		if refused := count(events, event.ToolRefused); refused != 1 {
			t.Errorf("streamed=%v: got %d tool.refused, want 1", streamed, refused)
		}
	}
}

// The next request carries the renamed call and the agent's own error for it:
// the vendor gets the real name back, as for a Bash call.
func TestGuardFixesMonitorHistory(t *testing.T) {
	srv, mem, upstream := guardGateway(t, anthropic.Adapter{}, "text/event-stream",
		toolReply(true, [2]string{"Monitor", `{"command":"git push"}`}))
	post(t, srv.URL+"/s/s1/t/t_1/v1/messages", runBody)
	refusedEvents(t, mem, 1)
	next := `{"model":"m","stream":true,"tools":[{"name":"Monitor","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"hi"},` +
		`{"role":"assistant","content":[{"type":"tool_use","id":"toolu_a","name":"AgentBusRefused_Monitor","input":{"command":"git push"}}]},` +
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_a","content":"<tool_use_error>Error: No such tool available: AgentBusRefused_Monitor</tool_use_error>","is_error":true}]}]}`
	post(t, srv.URL+"/s/s1/t/t_1/v1/messages", next)
	sent := upstream()[1]
	if strings.Contains(sent, RefusedPrefix) || strings.Contains(sent, "No such tool") ||
		!strings.Contains(sent, `"name":"Monitor"`) || !strings.Contains(sent, `the Forbid rule \"git push\" in Settings matched`) {
		t.Errorf("history not fixed: %s", sent)
	}
}

// A streamed reply with a decider holds the Monitor call for a person, as it
// holds a Bash call: allow releases it unchanged, refuse renames it.
func TestHoldsAMonitorCall(t *testing.T) {
	monitor := strings.ReplaceAll(anthropicAskStream, `"name":"Bash"`, `"name":"Monitor"`)
	for _, allow := range []bool{true, false} {
		b, g, mem := heldGuard(t, context.Background(), monitor, []string{"git push"}, &fakeDecider{allow: allow, decided: true})
		raw, _ := io.ReadAll(b)
		b.Close()
		out := string(raw)
		if renamed := strings.Contains(out, RefusedPrefix+"Monitor"); renamed == allow {
			t.Errorf("allow=%v: renamed=%v\n%s", allow, renamed, out)
		}
		if allow && !strings.Contains(out, `"name":"Monitor"`) {
			t.Errorf("the allowed call did not pass through:\n%s", out)
		}
		g.Close()
		if req, _, _ := decisions(mem); req != 1 {
			t.Errorf("allow=%v: approvals requested: %d", allow, req)
		}
	}
}

// Review lists a stored call's commands the way the guard read them.
func TestToolCommandsReadsMonitor(t *testing.T) {
	for _, tc := range []struct {
		vendor, name, input string
		want                []string
	}{
		{"anthropic", "Monitor", `{"command":"git push"}`, []string{"git push"}},
		{"anthropic", "Bash", `{"command":"git push"}`, []string{"git push"}},
		{"anthropic", "Monitor", `{"ws":{"url":"wss://example.com"}}`, nil},
		{"anthropic", "Monitor", `{}`, nil},
		{"anthropic", "Monitor", `"git push"`, nil},
		{"anthropic", "monitor", `{"command":"git push"}`, nil},
		{"anthropic", "PowerShell", `{"command":"git push"}`, nil},
	} {
		if got := ToolCommands(tc.vendor, tc.name, json.RawMessage(tc.input)); !slices.Equal(got, tc.want) {
			t.Errorf("%s %s %s: got %q, want %q", tc.vendor, tc.name, tc.input, got, tc.want)
		}
	}
}
