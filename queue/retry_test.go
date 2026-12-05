package queue

import (
	"testing"
	"time"
)

// The waits double from First up to Most.
func TestRetryWaits(t *testing.T) {
	p := RetryPolicy{First: time.Minute, Most: 8 * time.Minute, Tries: 8}
	want := []time.Duration{1, 2, 4, 8, 8, 8}
	for i, w := range want {
		if got := p.wait(i + 1); got != w*time.Minute {
			t.Errorf("try %d waits %v, want %v", i+1, got, w*time.Minute)
		}
	}
}
