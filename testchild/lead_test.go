//go:build unix

package testchild

import (
	"testing"
	"time"
)

// The dump comes at most 15 seconds before a -timeout, so a slow run loses
// little of its time, and never takes more than half of a short one.
func TestLead(t *testing.T) {
	for d, want := range map[time.Duration]time.Duration{
		40 * time.Minute: 15 * time.Second,
		10 * time.Minute: 6 * time.Second,
		time.Minute:      5 * time.Second,
		20 * time.Second: 5 * time.Second,
		6 * time.Second:  3 * time.Second,
	} {
		if got := Lead(d); got != want {
			t.Errorf("Lead(%v) = %v, want %v", d, got, want)
		}
	}
}
