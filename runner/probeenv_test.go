package runner

import (
	"slices"
	"testing"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/proctag"
)

// probeEnv tags a probe's commands with the probe's own tag, in place of a
// turn tag the runner carried, which they keep as one they run inside. The
// runner's workspace tag stays.
func TestProbeEnv(t *testing.T) {
	t.Parallel()
	got := probeEnv([]string{"A=1", "AGENTBUS_TURN=t_outer", "AGENTBUS_WORKSPACE=ws_x", "B=2"}, "probe_1")
	want := []string{"A=1", "AGENTBUS_WORKSPACE=ws_x", "B=2", "AGENTBUS_TURN=probe_1", "AGENTBUS_WITHIN=t_outer"}
	if !slices.Equal(got, want) {
		t.Fatalf("probeEnv: %q, want %q", got, want)
	}
}

// A probe and the stop of what its commands left running end within the
// probe interval, as harness.ProbeWorst alone does.
func TestProbeStopFitsTheInterval(t *testing.T) {
	t.Parallel()
	if w := harness.ProbeWorst() + proctag.StopTakes(probeGrace); w >= harness.ProbeEvery {
		t.Fatalf("a probe can take %s with its stop, the interval is %s", w, harness.ProbeEvery)
	}
}
