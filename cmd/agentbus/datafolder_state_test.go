package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/harness"
)

// A walled opencode turn's XDG_DATA_HOME is its session's own state folder
// (harness.SessionStateEnv), and its environment holds no AGENTBUS_HOME
// (run drops every AGENTBUS_ variable). So an agentbus command a turn runs
// resolves its data folder inside that state folder, never the runner's:
// the runner resolves its own once, at start, from its own environment
// (run, dataFolder), which no turn's variable reaches.
func TestDataFolderNeverThroughSessionState(t *testing.T) {
	t.Parallel()
	oc, ok := harness.Get("opencode")
	if !ok {
		t.Fatal("no opencode")
	}
	state := "/copies/.temps/ws_a/s_a.state"
	for _, runner := range [][]string{
		{"HOME=/h"},
		{"HOME=/h", "XDG_DATA_HOME=/xd"},
		{"HOME=/h", "AGENTBUS_HOME=/ab"},
	} {
		own, err := dataFolder(lookup(runner))
		if err != nil {
			t.Fatal(err)
		}
		var turn []string
		for _, kv := range runner {
			if !strings.HasPrefix(kv, "AGENTBUS_") {
				turn = append(turn, kv)
			}
		}
		turn = append(turn, harness.SessionStateEnv(oc.Info(), state)...)
		inTurn, err := dataFolder(lookup(turn))
		if err != nil {
			t.Fatal(err)
		}
		if inTurn == own {
			t.Errorf("runner env %q: a turn resolves the runner's data folder %s", runner, own)
		}
		if rel, err := filepath.Rel(state, inTurn); err != nil || !filepath.IsLocal(rel) {
			t.Errorf("runner env %q: a turn resolves its data folder at %s, outside its session's state folder", runner, inTurn)
		}
	}
}

// lookup is getenv over env, the last value of each name winning.
func lookup(env []string) func(string) string {
	return func(name string) string {
		v := ""
		for _, kv := range env {
			if k, val, ok := strings.Cut(kv, "="); ok && k == name {
				v = val
			}
		}
		return v
	}
}
