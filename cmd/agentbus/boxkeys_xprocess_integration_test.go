//go:build integration

package main

import (
	"net/http"
	"os"
	"testing"
)

// An agent whose key forbids running without the box runs all the same, on up's own
// runner process, and the next up says so as it starts.
func TestXProcAKeyThatWantsTheBoxStopsNoTurn(t *testing.T) {
	t.Parallel()
	bin := agentbusBinary(t)
	home := t.TempDir()
	loginFake(t)
	env := append(ownEnv(t).Environ(),
		usedHome(t, home),
		"PATH="+fakeAgentDir(t, "claude")+string(os.PathListSeparator)+ownEnv(t).Getenv("PATH"),
		"ABTEST_FAKE_AGENT=1",
		"ANTHROPIC_BASE_URL=", "OPENAI_BASE_URL=",
		"ABTEST_FAKE_STDOUT=done",
	)
	const says = "do not allow running without the box: Fenced. There is no box since 0.7.9"
	first := startUp(t, bin, "up1", "", env)
	x := &xproc{t: t, bin: bin, serverHome: home, base: "http://" + first.addr, tok: readToken(t, home)}
	t.Cleanup(func() { waitRunnerGone(t, home, first.addr) })
	agent := agentOf(t, x, map[string]any{"name": "Fenced", "harness": "claude", "access": "subscription",
		"policy": map[string]any{"forbid": []any{map[string]any{"action": "box"}}}})
	code, st := x.startTurnX(map[string]any{"agent": agent, "folder": realTemp(t), "prompt": "hi"})
	if code != http.StatusAccepted {
		t.Fatalf("its turn: %d %+v", code, st)
	}
	x.waitTurnEnd(st.Turn, "completed")
	if l := wallLevelOf(t, x, st.Session, st.Turn); l != "direct" {
		t.Errorf("its wall is %q, want direct", l)
	}
	first.stop(t)
	if first.says(says) {
		t.Error("up named the agent before there was one")
	}
	second := startUp(t, bin, "up2", first.addr, env)
	second.stop(t)
	if !second.says(says) {
		t.Error("up does not say whose key wants the box")
	}
}
