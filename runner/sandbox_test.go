package runner

import (
	"strings"
	"testing"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/wall"
)

// A runner refuses a Sandbox turn plainly when it cannot put that wall
// around it: its srt is missing, its build knows the Copy wall alone, or it
// has not probed yet. It runs one when its probe lists the level.
func TestSandboxWallRefusal(t *testing.T) {
	for _, c := range []struct {
		name   string
		walled *wall.Result
		want   string
	}{
		{"no probe yet", nil, "this turn must run in a sandbox wall, and this runner has not probed for one yet"},
		{"no srt", &wall.Result{Problem: wall.NotInstalled}, "this turn must run in a sandbox wall, and this runner cannot build one: " + wall.NotInstalled},
		{"a build that knows Copy alone", &wall.Result{Version: wall.Version, Levels: []string{queue.WallCopy}},
			"this turn must run in a sandbox wall, and this runner's build cannot put one around a turn: upgrade agentbus on this machine"},
		{"this build", &wall.Result{Version: wall.Version, Levels: wall.Levels}, ""},
	} {
		r := &Runner{walled: c.walled}
		got, _ := r.wallReading(queue.WallSandbox)
		if (c.want == "") != (got == "") || !strings.HasPrefix(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	if !wall.Builds(queue.WallSandbox) || !wall.Builds(queue.WallCopy) || wall.Sandbox != queue.WallSandbox {
		t.Errorf("the wall package builds %q; the queue names %s and %s", wall.Levels, queue.WallCopy, queue.WallSandbox)
	}
}

// A Copy turn's wall is read and built at its job's policy's level
// (jobs.PolicyOf through policy.LimitsOf), never at the stamp control keeps
// for older runners: sandbox for a Sandbox job, copy for a Copy one, and copy
// for a continuation an older build queued with no isolate.
func TestWallLevel(t *testing.T) {
	for _, c := range []struct {
		name string
		spec queue.Spec
		want string
	}{
		{"sandbox", queue.Spec{Isolate: true, Mode: queue.ModeSandbox}, queue.WallSandbox},
		{"copy", queue.Spec{Isolate: true}, queue.WallCopy},
		{"copy stamped sandbox", queue.Spec{Isolate: true, Wall: queue.WallSandbox}, queue.WallCopy},
		{"old continuation", queue.Spec{}, queue.WallCopy},
	} {
		at := &attempt{job: queue.Job{Kind: queue.KindTurn, Spec: c.spec}}
		if got := wallLevel(at); got != c.want {
			t.Errorf("%s: level %q, want %q", c.name, got, c.want)
		}
	}
}
