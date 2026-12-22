//go:build integration

package run

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
)

// Round 4, P2 (2026-12-21): the runner's probe of an agent's home, made
// while a turn of that agent runs on the person's login, reads the home's
// own login only, so it never marks the person's login as the home's. The
// stand-in status reads $CODEX_HOME/auth.json as codex does, following a
// link. Before round 4 a turn on the person's login put a link to the
// person's auth.json in the home, and a probe made then read yes.
func TestProbeDuringABorrowedTurnReadsTheHomesOwn(t *testing.T) {
	const agent = ids.AgentID("a_0123456789abcdef")
	real := personLogin(t)
	e := homeLoginEngine(t)
	codex, _ := harness.Get("codex")
	info := codex.Info()
	tool := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\n[ -f \"$CODEX_HOME/auth.json\" ] && exit 0\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	info.Program = tool
	set := e.setUpAgentHome(agent, real, codex, []string{"HOME=" + real}, true, false, nil, toolsPlace{base: t.TempDir()})
	if set.why != "" {
		t.Fatal(set.why)
	}
	defer set.login.remove()
	got := harness.ProbeHome(context.Background(), info, nil, func() []string { return []string{"PATH=/bin:/usr/bin", "HOME=" + real} }, set.dir)
	if got != harness.LoginNo {
		t.Errorf("a probe while a turn runs on the person's login read %s, want no: the home holds no login of its own", got)
	}
	if e.homes().HoldsOwnLogin(agent, info) {
		t.Error("the home reads as holding a login of its own")
	}
}
