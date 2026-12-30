//go:build integration

package run

import (
	"strings"
	"testing"
	"time"
)

// Cleaning an error costs its length, also when it is made of 8-bit control
// strings that never end ("\u009da" again and again): each was read to its
// line's end, so four times the text took twenty times as long. Measured as
// a ratio on the same machine, so a slow machine or -race does not change it.
func TestCleanTextOfOpenControlStringsIsLinear(t *testing.T) {
	timeOf := func(n int) time.Duration {
		text := strings.Repeat("\u009da", n/3)
		best := time.Duration(1 << 62)
		for range 3 {
			start := time.Now()
			cleanText(text)
			best = min(best, time.Since(start))
		}
		return best
	}
	small, big := timeOf(64<<10), timeOf(256<<10)
	t.Logf("64 KiB: %v, 256 KiB: %v", small, big)
	if big > 10*small {
		t.Fatalf("four times the text took %.1f times as long", float64(big)/float64(small))
	}
}
