package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

// A machine's row says the load its runner reported last, as it was sent: a 0
// stays 0 and a number left out stays out. A machine that reports none, as one
// of an older build, has none.
func TestRunnerRouteShowsItsLoad(t *testing.T) {
	t.Parallel()
	e, mac, _, _ := reportEnv(t)
	load := func() string {
		t.Helper()
		var v struct{ Load json.RawMessage }
		if raw := getAs(t, e, token, "/api/v0/runners/con_fedcba9876543210"); json.Unmarshal([]byte(raw), &v) != nil {
			t.Fatalf("the machine: %s", raw)
		}
		return string(v.Load)
	}
	if got := load(); got != "" {
		t.Errorf("a machine that reported no load: %s, want none", got)
	}
	for i, want := range []string{
		`{"scope":"cgroup","memory_limit_bytes":2147483648,"memory_available_bytes":1073741824,"cpu_utilization":0.5,"memory_stalled":0,"cpu_stalled":0.25}`,
		`{"scope":"host","memory_limit_bytes":17179869184,"memory_available_bytes":0,"cpu_utilization":0}`,
	} {
		body, _ := json.Marshal(map[string]any{"protocol": 29, "generation": 8 + i, "probed": true,
			"capabilities": map[string]any{"machine": "con_fedcba9876543210", "load": json.RawMessage(want)}})
		if code, raw := with(t, e, mac.Token, "POST", "/api/v0/runner/heartbeat", string(body)); code != http.StatusOK {
			t.Fatalf("report: %d %s", code, raw)
		}
		if got := load(); got != want {
			t.Errorf("load %s\nwant %s", got, want)
		}
	}
}
