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

// A Copy turn's wall is read and built at the job's own level: sandbox for a
// job control stamped with the Sandbox wall, copy for any other.
func TestWallLevel(t *testing.T) {
	for wallOf, want := range map[string]string{queue.WallSandbox: queue.WallSandbox, queue.WallCopy: queue.WallCopy, "": queue.WallCopy} {
		at := &attempt{job: queue.Job{Spec: queue.Spec{Wall: wallOf}}}
		if got := wallLevel(at); got != want {
			t.Errorf("a job with wall %q: level %q, want %q", wallOf, got, want)
		}
	}
}
