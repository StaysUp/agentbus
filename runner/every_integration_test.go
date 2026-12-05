//go:build integration

package runner

import (
	"context"
	"testing"
	"time"
)

// The probe loop starts a probe once an interval, counted from when the last
// one began: a probe's own time is not added to the gap between beats, which
// control's stale rule counts in intervals. Here a probe takes 9 tenths of
// an interval; waiting a whole interval after each would start one every 1.9.
func TestEveryCountsFromTheStart(t *testing.T) {
	const interval = 200 * time.Millisecond
	r := &Runner{}
	r.setInterval(interval.Milliseconds())
	ctx, cancel := context.WithCancel(context.Background())
	var starts []time.Time
	r.every(ctx, nil, func() {
		starts = append(starts, time.Now())
		if len(starts) == 6 {
			cancel()
			return
		}
		time.Sleep(interval * 9 / 10)
	})
	if span, most := starts[len(starts)-1].Sub(starts[0]), time.Duration(len(starts)-1)*interval*14/10; span > most {
		t.Fatalf("%d probes took %v, want at most %v: the interval was counted from each probe's end", len(starts), span, most)
	}
}
