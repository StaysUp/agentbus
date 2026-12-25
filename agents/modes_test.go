package agents

import (
	"errors"
	"testing"

	"github.com/staysup/agentbus/settings"
)

// A new agent needs a mode: one with none, or a word that names no mode, is
// refused with BadMode and nothing is stored: sandbox too, which 0.7.4 removed. An update that names none
// keeps the agent's mode.
func TestAgentModeOnCreateAndUpdate(t *testing.T) {
	s, _ := openAt(t, t.TempDir())
	for _, m := range []string{"", "admin", "sandbox"} {
		var bad *Invalid
		if _, err := s.Create(Fields{Name: "Plain", Harness: Claude, Access: Subscription, Mode: m}); !errors.As(err, &bad) || bad.Why != BadMode {
			t.Fatalf("a new agent with mode %q: %v, want %q", m, err, BadMode)
		}
	}
	if len(s.List()) != 0 {
		t.Fatalf("a refused agent was saved: %+v", s.List())
	}
	b, err := s.Create(Fields{Name: "Lead", Harness: Claude, Access: Subscription, Mode: settings.ModeDirect})
	if err != nil || b.Mode != settings.ModeDirect {
		t.Fatalf("a direct agent: %q %v", b.Mode, err)
	}
	if b, err = s.Update(b.ID, Fields{Name: "Lead two", Harness: Claude, Access: Subscription}); err != nil || b.Mode != settings.ModeDirect {
		t.Fatalf("an update naming no mode: %q %v, want direct kept", b.Mode, err)
	}
	if b, err = s.Update(b.ID, Fields{Name: "Lead two", Harness: Claude, Access: Subscription, Mode: settings.ModeCopy}); err != nil || b.Mode != settings.ModeCopy {
		t.Fatalf("an update to copy: %q %v", b.Mode, err)
	}
}
