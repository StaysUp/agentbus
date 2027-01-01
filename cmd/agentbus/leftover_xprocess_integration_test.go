//go:build integration

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A runner stopped hard leaves its turn's agent running. The record says the
// turn runs until its lease runs out, so the sweep at the next runner's start
// leaves that agent, and the session's next turn starts the moment the lease
// is gone. The runner stops the agent before that turn's own agent starts,
// and leaves the agent of a turn it runs itself.
func TestXProcNextTurnStartsAfterACrashedTurnsAgentIsGone(t *testing.T) {
	t.Parallel()
	folder, pids := t.TempDir(), t.TempDir()
	clock := filepath.Join(t.TempDir(), "clock")
	x := &xproc{t: t, bin: agentbusBinary(t), serverHome: t.TempDir()}
	loginFake(t)
	addr := x.spawn(t, "server", []string{"server", "-listen", "127.0.0.1:0", "-replay=false"},
		append(ownEnv(t).Environ(), usedHome(t, x.serverHome), "AGENTBUS_TEST_CLOCK_SKEW_FILE="+clock), reListening)
	x.base, x.tok = "http://"+addr, readToken(t, x.serverHome)
	// Each agent starts a holder that carries its turn's tag and outlives it,
	// then waits, so every turn here runs until the test ends.
	x.setAgentEnv("ABTEST_FAKE_DETACH="+pids, "ABTEST_FAKE_WAIT="+filepath.Join(t.TempDir(), "never"))
	home := t.TempDir()
	signInRunner(t, x.base, x.tok, home, "far")
	rn := x.startSweepRunner(t, home, folder)
	x.waitFolders(1)
	f := x.folders()[0]

	session := func() string {
		t.Helper()
		code, raw := x.post("/api/v0/sessions", map[string]any{"workspace": x.directWorkspace(f)})
		var s struct {
			Session string `json:"session"`
		}
		if code != 201 || json.Unmarshal(raw, &s) != nil {
			t.Fatalf("session: %d %s", code, raw)
		}
		return s.Session
	}
	start := func(session string) string {
		t.Helper()
		code, st := x.startTurnX(map[string]any{"session": session, "agent": "claude", "prompt": "work"})
		if code/100 != 2 || st.Turn == "" {
			t.Fatalf("turn: %d %+v", code, st)
		}
		return st.Turn
	}
	// holder waits for the turn's agent to start and answers its holder's pid.
	holder := func(turn string, step func()) (pid int) {
		t.Helper()
		waitFor(t, "the agent of "+turn+" to start", func() bool {
			step()
			b, _ := os.ReadFile(filepath.Join(pids, turn+".pid"))
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			return pid > 0
		})
		t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
		return pid
	}
	still := func() {}

	crashed := session()
	turn := start(crashed)
	left := holder(turn, still)
	rn.kill()

	// The next runner runs a turn of another session, on the same folder.
	x.startSweepRunner(t, home, folder)
	holder(start(session()), still)
	if !alive(left) {
		t.Fatal("the runner stopped an agent of a turn the record says still runs")
	}

	// The lease runs out by control's clock, as in
	// TestXProcSavedTreeStopsAShellAfterARestart, and the next turn starts.
	next := start(crashed)
	skew := time.Duration(0)
	running := holder(next, func() {
		if state := x.turnState(turn); state == "working" || state == "submitted" {
			skew += 10 * time.Second
			moveClockOn(t, clock, skew)
			x.post("/api/v0/turns/"+turn+"/stop", nil)
		}
	})
	if alive(left) {
		t.Fatalf("the agent of the crashed turn (pid %d) still runs beside the agent of the session's next turn", left)
	}

	// One more turn starts beside it, with the clock left alone: moved on, it
	// may end the lease of a turn that runs.
	holder(start(session()), still)
	if !alive(running) {
		t.Fatal("the runner stopped the agent of a turn it runs")
	}
}
