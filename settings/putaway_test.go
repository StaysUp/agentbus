package settings

import (
	"math"
	"strings"
	"testing"
	"time"
)

// [workspaces] put_away_after_minutes: 30 by default, 0 is off, below 0 is
// refused, and the starter file writes it.
func TestPutAwayAfter(t *testing.T) {
	if d, on := DefaultPolicy().PutAwayAfter(); !on || d != 30*time.Minute {
		t.Fatalf("default: %v %v", d, on)
	}
	p, err := ParsePolicy([]byte("[workspaces]\nput_away_after_minutes = 0\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, on := p.PutAwayAfter(); on {
		t.Fatal("0 is off")
	}
	if _, err := ParsePolicy([]byte("[workspaces]\nput_away_after_minutes = -1\n")); err == nil {
		t.Fatal("below 0 is refused")
	}
	// A number past what a Duration holds waits as long as one can, not a
	// negative or short wait (153722868 minutes overflowed to negative).
	for _, m := range []string{"153722867", "153722868", "99999999999"} {
		p, err := ParsePolicy([]byte("[workspaces]\nput_away_after_minutes = " + m + "\n"))
		if d, on := p.PutAwayAfter(); err != nil || !on || d != math.MaxInt64/time.Minute*time.Minute {
			t.Fatalf("%s minutes: %v %v %v", m, d, on, err)
		}
	}
	if !strings.Contains(PolicyStarter, "put_away_after_minutes = 30") {
		t.Fatal("the starter file holds the key")
	}
	p, err = DecodePolicy([]byte(`{"workspaces":{"put_away_after_minutes":5}}`))
	if d, on := p.PutAwayAfter(); err != nil || !on || d != 5*time.Minute {
		t.Fatalf("JSON: %v %v %v", d, on, err)
	}
}
