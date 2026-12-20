package redact

import (
	"fmt"
	"strings"
	"testing"
)

// fill remembers more than MaxKnownBytes of new values in s.
func fill(s *Set, tag string) {
	for i := range MaxKnownBytes/(MaxKnownLen-64) + 2 {
		s.Remember(fmt.Sprintf("%s-%06d-%s", tag, i, strings.Repeat("x", MaxKnownLen-32)))
	}
}

// A held value is never forgotten while held, however much is remembered
// after it (reported privately 2026-12-17: refused calls pushed a turn's
// secrets out). Two holds of one value keep it until both are released.
// Released, it is remembered as the newest value, and forgotten in its turn.
func TestHoldKeepsValuesUntilReleased(t *testing.T) {
	s := &Set{}
	const secret = "ghp_heldsecret0123456789abcdef"
	s.Remember(secret)
	first := s.Hold(secret)
	second := s.Hold(secret, "short")
	fill(s, "a")
	if !s.Knows(secret) {
		t.Fatal("a held value was forgotten")
	}
	first()
	first() // a second call does nothing
	fill(s, "b")
	if !s.Knows(secret) {
		t.Fatal("a value still held once was forgotten")
	}
	second()
	if !s.Knows(secret) {
		t.Fatal("a released value was forgotten at once")
	}
	fill(s, "c")
	if s.Knows(secret) {
		t.Fatal("a released value was never forgotten")
	}
	// Held before it was known: it is known from the hold on.
	const fresh = "ghp_freshsecret0123456789abcdef"
	release := s.Hold(fresh)
	fill(s, "d")
	if !s.Knows(fresh) {
		t.Fatal("a value held before it was remembered was forgotten")
	}
	release()
	if strings.Contains(s.Hide("x "+fresh+" y"), fresh) {
		t.Fatal("a released value is not hidden")
	}
}
