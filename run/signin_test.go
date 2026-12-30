package run

import (
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/redact"
)

// #935: missing-login sentences that a person reads name where to copy the
// login line in the cockpit and name no API address. Each fits on one error
// line and keeps its text across redaction.
func TestHomeSignInErrorPointsToCockpitNotAPI(t *testing.T) {
	t.Parallel()
	for _, h := range harness.All() {
		info := h.Info()
		if info.HomeLogin == nil {
			continue
		}
		for _, msg := range []string{
			NotSignedInHome(info, "build-box"),
			SignedOutHome(info, "build-box"),
			NotSignedInHome(info, ""),
			SignedOutHome(info, ""),
		} {
			if strings.Contains(msg, "/api/") || strings.Contains(msg, "GET ") {
				t.Errorf("%s: missing-login sentence names an API address: %q", info.Name, msg)
			}
			if !strings.Contains(msg, "cockpit") || !strings.Contains(msg, "Logins") {
				t.Errorf("%s: missing-login sentence should point to Logins in the cockpit: %q", info.Name, msg)
			}
			if len(msg) > event.ErrorLineMax {
				t.Errorf("%s: len %d exceeds ErrorLineMax (%d): %q", info.Name, len(msg), event.ErrorLineMax, msg)
			}
			if got := redact.String(msg); got != msg {
				t.Errorf("%s: redacted changed sentence from %q to %q", info.Name, msg, got)
			}
		}
	}
}
