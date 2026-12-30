package run

import (
	"strings"
	"testing"

	"github.com/staysup/agentbus/harness"
)

// #935: a person reads the sentence a turn ends with when its agent's home
// has no login, or one that ran out. It says where the login line is in the
// cockpit and names no API address: a caller of the API finds the line in
// GET /api/v0/runners (logins), whose description says so. Every harness
// with a login, with a short machine name and one too long to fit (UnnamedMachine).
func TestMissingLoginNamesTheCockpitNotTheAPI(t *testing.T) {
	long := strings.Repeat("m", 300)
	for _, h := range harness.All() {
		info := h.Info()
		if len(info.StatusArgs) == 0 {
			// No login of its own to miss, such as shell.
			continue
		}
		for _, machine := range []string{"r", long} {
			for name, s := range map[string]string{
				"not signed in": NotSignedInHome(info, machine),
				"signed out":    SignedOutHome(info, machine),
				"ran out":       signInRanOut(info, info.SignInExpired, machine, false, true, true),
			} {
				if info.SignInExpired == "" && name == "ran out" {
					continue
				}
				if strings.Contains(s, "/api/") {
					t.Errorf("%s, %s: %q names an API address", info.Name, name, s)
				}
				if !strings.Contains(s, "Sign-ins on the agent's page in the cockpit") {
					t.Errorf("%s, %s: %q does not say where the login line is", info.Name, name, s)
				}
			}
		}
	}
}
