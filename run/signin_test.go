package run

import (
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
)

// #935: a person reads these sentences, so none names an API address. Each
// says where the login line is in the cockpit, and is never cut.
func TestAMissingLoginNamesNoAPIAddress(t *testing.T) {
	for _, h := range harness.All() {
		i := h.Info()
		for _, machine := range []string{"build-box", strings.Repeat("m", 255)} {
			for _, got := range []string{NotSignedInHome(i, machine), SignedOutHome(i, machine)} {
				if strings.Contains(got, "/api/") || strings.Contains(got, "GET ") {
					t.Errorf("%s: %q names an API address", i.Name, got)
				}
				if !strings.Contains(got, "the agent's page in the cockpit, under Logins") {
					t.Errorf("%s: %q does not say where the login line is", i.Name, got)
				}
				if len(got) > event.ErrorLineMax {
					t.Errorf("%s: %d bytes, past an error's %d: %q", i.Name, len(got), event.ErrorLineMax, got)
				}
			}
		}
	}
}

// What each tool that has a login of its own was seen to write when that login
// ran out (harness's TestErrorEnd holds each whole line, with its source), and
// what the vendor's 401 alone gives for one that no text is known for.
const (
	claudeRanOut  = "OAuth access token has expired. Re-authenticate to continue."
	claudeRanOut2 = "Failed to authenticate: OAuth token has expired. Run `claude auth login`"
	// codexNotRenewed is how codex-cli 0.180.0 ended a turn on a made-up login a
	// month old (2026-12-31, macOS).
	codexNotRenewed = "Your access token could not be refreshed. Please log out and sign in again."
	codexRanOut     = "unexpected status 401 Unauthorized: Your authentication token has expired. Please sign in again., url: http://127.0.0.1:47409/v1/responses"
)

// #933: a turn whose login or key no longer works says which tool, on which
// machine and how to put it right, then what the tool said.
func TestLoginEndedNamesTheToolTheMachineAndTheCure(t *testing.T) {
	home, machine := credential{ownLogin: true, homeLogin: true}, credential{ownLogin: true}
	token := credential{ownLogin: true, loginEnv: "CLAUDE_CODE_OAUTH_TOKEN"}
	const copyIt = " no longer works. Copy the login line from the agent's page in the cockpit, under Logins, and run it there, then send again in a minute."
	for _, c := range []struct {
		name, tool, line string
		status           int
		why              string
		on               credential
		want             string
	}{
		{"claude, the machine's login", "claude", claudeRanOut, 0, "", machine,
			"Claude Code's login on build-box no longer works. Run `claude auth login` there, then send again. Claude Code said: " + claudeRanOut},
		{"claude, the runner's environment's", "claude", claudeRanOut, 0, "", token,
			"Claude Code's login on build-box no longer works. The runner there takes it from CLAUDE_CODE_OAUTH_TOKEN: set a new one, start the runner again, then send again. Claude Code said: " + claudeRanOut},
		{"claude, the other text", "claude", claudeRanOut2, 0, "", machine,
			"Claude Code's login on build-box no longer works. Run `claude auth login` there, then send again. Claude Code said: " + claudeRanOut2},
		{"claude, the home's login", "claude", claudeRanOut, 0, "", home,
			"Claude Code's login for this agent on build-box" + copyIt + " Claude Code said: " + claudeRanOut},
		{"claude, by the 401 alone", "claude", "words never seen before", 401, "expired", machine,
			"Claude Code's login on build-box no longer works. Run `claude auth login` there, then send again. Claude Code said: words never seen before"},
		{"codex, the machine's login", "codex", codexRanOut, 0, "", machine,
			"Codex's login on build-box no longer works. Run `codex login` there, then send again. Codex said: " + codexRanOut},
		{"codex, a login it could not renew", "codex", codexNotRenewed, 0, "", machine,
			"Codex's login on build-box no longer works. Run `codex login` there, then send again. Codex said: " + codexNotRenewed},
		{"codex, by the 401, it wrote nothing", "codex", "", 401, "Your authentication token\nerror: has expired.", machine,
			"Codex's login on build-box no longer works. Run `codex login` there, then send again. The vendor said: error: has expired."},
		{"codex, by the 401, with no line to show", "codex", "", 401, "  - item", machine,
			"Codex's login on build-box no longer works. Run `codex login` there, then send again."},
		{"agy, by the 401 alone", "agy", "words never seen before", 401, "", machine,
			"Antigravity's login on build-box no longer works. Run `agy` there, then send again. Antigravity said: words never seen before"},
		{"agy, the home's login", "agy", "", 401, "", home, "Antigravity's login for this agent on build-box" + copyIt},
		{"claude, on a key", "claude", claudeRanOut, 0, "", credential{access: harness.API},
			"The Anthropic API key Claude Code used on build-box was refused. Set it again on the Models page in the cockpit, then send again. Claude Code said: " + claudeRanOut},
		{"opencode, on a key, by the 401", "opencode", "Unauthorized", 401, "", credential{access: harness.OpenRouter},
			"The OpenRouter key OpenCode used on build-box was refused. Set it again on the Models page in the cockpit, then send again. OpenCode said: Unauthorized"},
	} {
		h, _ := harness.Get(c.tool)
		if got := loginEnded(h.Info(), c.line, c.status, c.why, "build-box", c.on); got != c.want {
			t.Errorf("%s:\n%q\nwant\n%q", c.name, got, c.want)
		}
	}
}

// Another failure is never called a login that ran out.
func TestAnotherFailureIsNoLoginThatEnded(t *testing.T) {
	own := credential{ownLogin: true}
	for _, c := range []struct {
		name, tool, line string
		status           int
		why              string
	}{
		{"a plan limit", "claude", "You've hit your limit", 429, "rate limited"},
		{"a refusal", "claude", "API Error: 403", 403, "not allowed"},
		{"no network", "claude", "API Error: Connection refused — a firewall or proxy may be blocking it (ECONNREFUSED)", 502, "the vendor could not be reached"},
		{"no network, no call", "codex", "Connection failed: error sending request", 0, ""},
		{"agy, which waited or was refused", "agy", "authentication failed or timed out", 0, ""},
		{"a tool logged in with a wrong key, by its line", "codex", "unexpected status 401 Unauthorized: Incorrect API key provided", 401, ""},
		{"a tool logged in with a wrong key, by the vendor", "claude", "it failed", 401, "invalid x-api-key"},
		{"nothing said", "claude", "", 0, ""},
	} {
		h, _ := harness.Get(c.tool)
		if got := loginEnded(h.Info(), c.line, c.status, c.why, "build-box", own); got != "" {
			t.Errorf("%s: %q, want the tool's own words to stand", c.name, got)
		}
	}
}

// The sentence is never cut, whatever the machine's name and however much the
// tool wrote: only the tool's words are.
func TestLoginEndedKeepsItsOwnWordsWhole(t *testing.T) {
	for _, h := range harness.All() {
		for _, on := range []credential{{ownLogin: true}, {ownLogin: true, homeLogin: true}, {ownLogin: true, loginEnv: "CLAUDE_CODE_OAUTH_TOKEN"}} {
			for _, machine := range []string{"", "build-box", strings.Repeat("m", 255)} {
				ours := loginEnded(h.Info(), "", 401, "", machine, on)
				got := loginEnded(h.Info(), strings.Repeat("why it failed ", 40), 401, "", machine, on)
				if ours == "" || !strings.HasPrefix(got, ours) || len(got) > event.ErrorLineMax {
					t.Errorf("%s: %d bytes %q, want it to start with %q", h.Info().Name, len(got), got, ours)
				}
			}
		}
	}
}
