package runner

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// The wait doubles up to MaxRetry, a failure inside a wait does not make it
// longer, and an answer ends it. It grows, and so is logged, only on its way
// to MaxRetry: a long outage logs one line per step, not one per wait.
func TestRetry(t *testing.T) {
	var b retry
	now := time.Unix(0, 0)
	var steps []time.Duration
	for i := range 8 {
		wait, grew := b.failed(now)
		if grew != (i < 4) {
			t.Fatalf("failure %d after the wait: %v, grew %v", i+1, wait, grew)
		}
		if w, grew := b.failed(now.Add(wait / 2)); grew || w != wait-wait/2 {
			t.Fatalf("a failure inside the wait: %v %v", w, grew)
		}
		steps = append(steps, wait)
		now = now.Add(wait)
	}
	want := []time.Duration{1, 2, 4, 5, 5, 5, 5, 5}
	for i, w := range want {
		if steps[i] != w*time.Second {
			t.Fatalf("steps %v", steps)
		}
	}
	if !b.answered() || b.answered() {
		t.Fatal("answered")
	}
	if wait, _ := b.failed(now); wait != time.Second {
		t.Fatalf("after an answer: %v", wait)
	}
	if got := retryLine("http://10.0.0.2:8787", "a take", 0, 4*time.Second, ""); got != "control at http://10.0.0.2:8787 is not reachable; retrying in 4s" {
		t.Fatal(got)
	}
	if got := retryLine("http://x", "a heartbeat", 503, 30*time.Second, ""); got != "control at http://x answered 503 to a heartbeat; retrying in 30s" {
		t.Fatal(got)
	}
	const why = "this runner speaks another runner protocol than control (7): run the same agentbus release on both"
	if got, want := retryLine("http://x", "a take", 400, 30*time.Second, why), "control at http://x answered 400 to a take: "+why+"; retrying in 30s"; got != want {
		t.Fatalf("%q, want %q", got, want)
	}
}

// Control's reason for a refusal is one short line: trimmed, and cut at a
// character's own edge when it is long.
func TestRefusalLine(t *testing.T) {
	if got := refusalLine("  \n this runner speaks another runner protocol than control (7): run the same agentbus release on both \n"); got != "this runner speaks another runner protocol than control (7): run the same agentbus release on both" {
		t.Fatalf("%q", got)
	}
	if got := refusalLine(""); got != "" {
		t.Fatalf("%q", got)
	}
	// A line break in the reason is a space: one reason, one log line, for
	// every Logf, not only the service log that masks line breaks itself.
	if got := refusalLine("first\nsecond"); got != "first second" {
		t.Fatalf("%q", got)
	}
	if got := refusalLine("first\r\nsecond"); strings.ContainsAny(got, "\r\n") {
		t.Fatalf("%q holds a line break", got)
	}
	// A reason of exactly refusalMax bytes is kept whole.
	if long := strings.Repeat("a", refusalMax); refusalLine(long) != long {
		t.Fatalf("a reason of %d bytes was cut", refusalMax)
	}
	// A longer one is cut to refusalMax with its ellipsis inside that bound,
	// and no character is left half written.
	got := refusalLine(strings.Repeat("a", refusalMax-1) + "\u00e9" + strings.Repeat("b", 50))
	if want := strings.Repeat("a", refusalMax-len(refusalCut)) + refusalCut; got != want {
		t.Fatalf("cut reason %q, want %q", got, want)
	}
	if !utf8.ValidString(got) || len(got) > refusalMax {
		t.Fatalf("cut reason %q is not valid UTF-8 within %d bytes", got, refusalMax)
	}
	// A cut that lands inside a character steps back to that character's
	// own edge, and the ellipsis still fits: this one would have made the
	// line %d bytes before the ellipsis was counted.
	got = refusalLine(strings.Repeat("a", refusalMax-4) + "\u00e9" + strings.Repeat("b", 50))
	if want := strings.Repeat("a", refusalMax-4) + refusalCut; got != want {
		t.Fatalf("cut reason %q, want %q", got, want)
	}
	if !utf8.ValidString(got) || len(got) > refusalMax {
		t.Fatalf("cut reason %q is not valid UTF-8 within %d bytes", got, refusalMax)
	}
}
