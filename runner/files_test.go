package runner

import (
	"context"
	"testing"
	"time"

	"github.com/staysup/agentbus/clock"
	"github.com/staysup/agentbus/homefiles"
	"github.com/staysup/agentbus/jobs"
)

// A file of an agent's has the time its own size needs on a slow line, on top of a
// small call's. With a small call's alone, one of 1 MiB was cut and asked for again
// from its start, and the turn never started.
func TestAFileHasTheTimeItsSizeNeeds(t *testing.T) {
	const limit = CallLimit
	a := &oneStatus{status: 200}
	at := attemptOver(a, limit)
	small, big := homefiles.File{Hash: "small", Size: 10}, homefiles.File{Hash: "big", Size: homefiles.MaxFileBytes}
	at.agent = &jobs.TurnAgent{Files: map[string]homefiles.File{"CLAUDE.md": small, "skills/a/logo.png": big}}
	for _, f := range []homefiles.File{small, big} {
		from := clock.Now()
		if _, err := at.file(context.Background(), f.Hash); err != nil {
			t.Fatal(err)
		}
		to := clock.Now()
		// The ask's own few bytes add some milliseconds.
		want := limit + time.Duration(f.Size)*time.Second/jobs.BodyRate
		if a.until.Before(from.Add(want)) || a.until.After(to.Add(want+time.Second)) {
			t.Errorf("a file of %d bytes may take until %v, want %v after %v", f.Size, a.until, want, from)
		}
	}
}
