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
	dir := t.TempDir()
	result := map[string]any{
		"label": "metrics", "task": 1, "check": map[string]any{"done": true},
		"tools": map[string]any{"calls": []any{
			map[string]any{"id": "current", "name": "mcp__agentbus_0123abcd__call_api", "input": map[string]any{}},
			map[string]any{"id": "old", "name": "mcp__agentbus__call_api", "input": map[string]any{}},
			map[string]any{"id": "exec", "name": "exec", "input": "tools.mcp__agentbus_0123abcd__call_api({}); tools.mcp__agentbus_0123abcd__list_agents({})"},
			map[string]any{"id": "other", "name": "mcp__agentbusx__call_api", "input": map[string]any{}},
		}},
		"events": map[string]any{"events": []any{}},
	}
	b, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "result.json")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("python3", filepath.Join("..", "agenttest", "agenttest.py"), "show", path).CombinedOutput()
	if err != nil {
		t.Fatalf("agenttest show: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), `"api_calls": 4`) {
		t.Fatalf("session-named and legacy tools were not counted accurately: %s", out)
	}
}
