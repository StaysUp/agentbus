package clock

import (
	"testing"
	"time"
)

// Now carries no monotonic reading, so its spans are wall spans: a Time
// with one prints "m=" in its String.
func TestNowIsWallOnly(t *testing.T) {
	if n := Now(); n != n.Round(0) {
		t.Fatalf("Now carries a monotonic reading: %s", n)
	}
}

// Since never reads below zero, for a time ahead of the clock (a clock set
// back), and reads a past time's span. The span has a minute's margin: two
// wall reads may step back a little between them (a clock set by NTP).
func TestSinceNeverBelowZero(t *testing.T) {
	if d := Since(Now().Add(time.Hour)); d != 0 {
		t.Fatalf("Since a time an hour ahead = %s, want 0", d)
	}
	if d := Since(Now().Add(-time.Hour)); d < time.Hour-time.Minute {
		t.Fatalf("Since a time an hour back = %s, want about an hour", d)
	}
}
