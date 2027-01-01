//go:build integration

package releasecheck

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgenttestCountsSessionNamedAgentbusTools(t *testing.T) {
	// The API is oldest-first and uses next_after; verify the collector keeps
	// both pages and only marks the trace complete at a null cursor.
	collector := `
import importlib.util, sys
spec = importlib.util.spec_from_file_location("agenttest", sys.argv[1])
m = importlib.util.module_from_spec(spec); spec.loader.exec_module(m)
class Fake:
    def __init__(self): self.i = 0
    def call(self, method, path):
        self.i += 1
        assert path == ("/api/v0/sessions/s/events?turn=t" if self.i == 1 else "/api/v0/sessions/s/events?turn=t&store=st_123&after=7")
        return {"store": "st_123", "events": [{"seq": self.i}], "next_after": 7 if self.i == 1 else None}
c = Fake()
client = m.Client.__new__(m.Client); client.call = c.call
got = client.turn_events("s", "t", True)
assert got == {"store": "st_123", "events": [{"seq": 1}, {"seq": 2}], "next_after": None, "trace_complete": True}, got
c = Fake(); client.call = c.call
assert client.turn_events("s", "t", False)["trace_complete"] is False
for error in (OSError("connection"), ValueError("bad JSON")):
    def fail(method, path): raise error
    client.call = fail
    assert client.turn_events("s", "t", True)["trace_complete"] is False
`
	if out, err := exec.Command("python3", "-c", collector, filepath.Join("..", "agenttest", "agenttest.py")).CombinedOutput(); err != nil {
		t.Fatalf("event pagination collector: %v\n%s", err, out)
	}
	failedPage := `
import importlib.util, sys
spec = importlib.util.spec_from_file_location("agenttest", sys.argv[1])
m = importlib.util.module_from_spec(spec); spec.loader.exec_module(m)
class Fake:
    def __init__(self): self.i = 0
    def call(self, method, path):
        self.i += 1
        if self.i == 1: return {"store": "st_123", "events": [{"seq": 1}], "next_after": 7}
        assert path == "/api/v0/sessions/s/events?turn=t&store=st_123&after=7"
        raise RuntimeError("GET /api/v0/sessions/s/events?turn=t&store=st_123&after=7: 409 {\"error\":\"store mismatch\"}")
c = Fake()
client = m.Client.__new__(m.Client); client.call = c.call
got = client.turn_events("s", "t", True)
assert got["trace_complete"] is False and got["events"] == [{"seq": 1}] and got["store"] == "st_123", got
`
	if out, err := exec.Command("python3", "-c", failedPage, filepath.Join("..", "agenttest", "agenttest.py")).CombinedOutput(); err != nil {
		t.Fatalf("event pagination 409 handling: %v\n%s", err, out)
	}
	invalidPage := `
import importlib.util, sys
spec = importlib.util.spec_from_file_location("agenttest", sys.argv[1])
m = importlib.util.module_from_spec(spec); m.__spec__ = spec; spec.loader.exec_module(m)
class Fake:
    def call(self, method, path): return {"store": "st_123", "next_after": None}
client = m.Client.__new__(m.Client); client.call = Fake().call
assert client.turn_events("s", "t", True)["trace_complete"] is False
`
	if out, err := exec.Command("python3", "-c", invalidPage, filepath.Join("..", "agenttest", "agenttest.py")).CombinedOutput(); err != nil {
		t.Fatalf("invalid event page handling: %v\n%s", err, out)
	}

	dir := t.TempDir()
	result := map[string]any{
		"label": "metrics", "task": 1, "check": map[string]any{"done": true},
		"tools": map[string]any{"calls": []any{
			map[string]any{"id": "current", "name": "mcp__agentbus_0123abcd__call_api", "input": map[string]any{}},
			map[string]any{"id": "old", "name": "mcp__agentbus__call_api", "input": map[string]any{}},
			map[string]any{"id": "exec", "name": "exec", "input": "tools.mcp__agentbus_0123abcd__call_api({}); tools.mcp__agentbus_0123abcd__list_agents({})"},
			map[string]any{"id": "other", "name": "mcp__agentbusx__call_api", "input": map[string]any{}},
		}},
		"events": map[string]any{"trace_complete": true, "events": []any{
			map[string]any{"kind": "tool.served", "tool_error": false},
			map[string]any{"kind": "tool.served", "tool_error": true},
			map[string]any{"kind": "tool.completed", "tool_id": "current", "tool_output": "HTTP 400"},
			map[string]any{"kind": "tool.completed", "tool_id": "old", "tool_output": "ok"},
			map[string]any{"kind": "tool.completed", "tool_id": "exec", "tool_output": "ok"},
		}},
	}
	b, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "result.json")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	show := func(p string) []byte {
		t.Helper()
		out, err := exec.Command("python3", filepath.Join("..", "agenttest", "agenttest.py"), "show", p).CombinedOutput()
		if err != nil {
			t.Fatalf("agenttest show: %v\n%s", err, out)
		}
		return out
	}
	out := show(path)
	if !strings.Contains(string(out), `"mcp_served": 2`) || !strings.Contains(string(out), `"mcp_errors": 1`) {
		t.Fatalf("recorded tool.served metrics were not counted: %s", out)
	}
	if !strings.Contains(string(out), `"api_calls": 4`) {
		t.Fatalf("session-named and legacy tools were not counted accurately: %s", out)
	}
	if !strings.Contains(string(out), `"api_failed": 1`) {
		t.Fatalf("completed tool failures were not counted: %s", out)
	}

	delete(result["events"].(map[string]any), "trace_complete")
	legacy := filepath.Join(dir, "legacy.json")
	b, err = json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := string(show(legacy)); !strings.Contains(got, `"mcp_served": "unknown"`) || !strings.Contains(got, `"mcp_errors": "unknown"`) || !strings.Contains(got, `"api_failed": 1`) {
		t.Fatalf("legacy trace metrics were not marked unknown, or its recorded failure was not counted: %s", got)
	}

	result["events"] = map[string]any{"trace_complete": true, "events": []any{
		map[string]any{"kind": "tool.completed", "tool_id": "current", "tool_output": "HTTP 400"},
	}}
	partial := filepath.Join(dir, "partial.json")
	b, err = json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(partial, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := string(show(partial)); !strings.Contains(got, `"api_failed": "at least 1"`) {
		t.Fatalf("a known failure was hidden while other answers were missing: %s", got)
	}

	result["events"] = map[string]any{"trace_complete": true, "events": []any{}}
	empty := filepath.Join(dir, "empty.json")
	b, err = json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(empty, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := string(show(empty)); !strings.Contains(got, `"mcp_served": 0`) || !strings.Contains(got, `"mcp_errors": 0`) || !strings.Contains(got, `"api_failed": "unknown"`) {
		t.Fatalf("complete trace with no served events was not counted as zero: %s", got)
	}
}
