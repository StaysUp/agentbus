//go:build integration

package redact

import (
	"strings"
	"testing"
	"time"
)

// r3#15: hiding a text costs the same whatever the values' lengths, even for
// a text that nearly holds a long value at every position. strings.Replacer
// compared the whole value there: its time grew with the value's length,
// about 30 times slower for an 8 KiB value than for a short one. Measured as
// a ratio on the same text, so a slow machine or -race does not change it.
func TestHideNearMatchIsLinear(t *testing.T) {
	text := strings.Repeat("A", 2<<20)
	timeOf := func(v string) time.Duration {
		var s Set
		s.Remember(v, "FAKEother0123456789")
		best := time.Duration(1 << 62)
		for range 3 {
			start := time.Now()
			if got := s.Hide(text); got != text {
				t.Fatal("changed a text that holds no value")
			}
			best = min(best, time.Since(start))
		}
		return best
	}
	short := timeOf(strings.Repeat("A", 31) + "B")
	long := timeOf(strings.Repeat("A", MaxKnownLen-1) + "B")
	t.Logf("a 32-byte value: %v, an %d-byte value: %v", short, MaxKnownLen, long)
	if long > 4*short {
		t.Fatalf("the long value took %.1f times as long", float64(long)/float64(short))
	}
}

// Codex round 4, #6: values of many lengths cost no more than one: a text
// is read once, not once per length.
func TestHideManyLengthsIsLinear(t *testing.T) {
	text := strings.Repeat("Z", 1<<20)
	timeOf := func(s *Set) time.Duration {
		best := time.Duration(1 << 62)
		for range 3 {
			start := time.Now()
			if got := s.Hide(text); got != text {
				t.Fatal("changed a text that holds no value")
			}
			best = min(best, time.Since(start))
		}
		return best
	}
	var one, many Set
	one.Remember(strings.Repeat("A", 15) + "B")
	for n := MinKnown; n <= 1000; n++ {
		many.Remember(strings.Repeat("A", n-1) + "B")
	}
	a, b := timeOf(&one), timeOf(&many)
	t.Logf("one length: %v, %d lengths: %v", a, 1000-MinKnown+1, b)
	if b > 4*a {
		t.Fatalf("many lengths took %.1f times as long", float64(b)/float64(a))
	}
}
