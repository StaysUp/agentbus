//go:build integration

package runner

import (
	"testing"
	"time"
)

// The probe loop starts a probe once an interval, counted from when the last
// one began: a probe's own time is not added to the gap between beats, which
// control's stale rule counts in intervals. Here a probe takes 9 tenths of
// an interval; waiting a whole interval after each would start one every 1.9.
func TestEveryCountsFromTheStart(t *testing.T) {
	const interval = 200 * time.Millisecond
	began := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		took, want time.Duration
	}{
		{0, interval},
		{interval * 9 / 10, interval / 10}, // waiting a whole interval would start one every 1.9
		{interval, 0},
		{2 * interval, -interval}, // a probe longer than the interval: the next starts at once
	} {
		if got := untilNext(began, began.Add(c.took), interval); got != c.want {
			t.Errorf("a probe that took %v: the next in %v, want %v", c.took, got, c.want)
		}
	}
}
