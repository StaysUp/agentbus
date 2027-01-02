//go:build integration

package run

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// verboseClaude stands in for Claude Code 2.1.358 as seen live on 2027-01-02:
// with "verbose": true in a settings file, -p --output-format json prints one
// JSON list of every message, its result last, and not the result alone. A
// "verbose": false in --settings wins over the files. After a list it exits, so
// a turn that does not read its result ends at once.
const verboseClaude = `#!/bin/sh
grep -q '"verbose":true' .claude/settings.json || { echo "the test's project settings are not there" >&2; exit 9; }
verbose=true
while [ $# -gt 0 ]; do
  if [ "$1" = --settings ]; then grep -q '"verbose":false' "$2" && verbose=false; shift; fi
  shift
done
if $verbose; then
  echo '[{"type":"system","subtype":"init","session_id":"s1"},'"$RESULT"']'
  exit 1
fi
echo "$RESULT"
`

// Claude Code's own "verbose" setting, here the one in a project's
// .claude/settings.json, does not hide its result line: a turn that failed
// says why, and one whose harness stays up after its result is ended.
func TestClaudeResultIsReadWithItsVerboseSettingOn(t *testing.T) {
	for _, tc := range []struct {
		name, result, then, state, why string
		lingers                        bool
	}{
		{"a failed turn", `{"type":"result","is_error":true,"session_id":"s1","result":"API Error: 529 Overloaded"}`,
			"exit 1\n", store.TurnFailed, "API Error: 529 Overloaded", false},
		{"a harness that stays up", `{"type":"result","subtype":"success","session_id":"s1","result":"done"}`,
			"exec sleep 3600\n", store.TurnCompleted, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claude, folder := filepath.Join(t.TempDir(), "claude"), t.TempDir()
			if err := os.WriteFile(claude, []byte(verboseClaude+tc.then), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(folder, ".claude"), 0o700); err != nil {
				t.Fatal(err)
			}
			writePerm(t, filepath.Join(folder, ".claude", "settings.json"), `{"verbose":true}`)
			policy := filepath.Join(t.TempDir(), settings.PolicyFile)
			writePerm(t, policy, "")
			st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
			if err != nil {
				t.Fatal(err)
			}
			h, ok := harness.Get("claude")
			if !ok {
				t.Fatal("no claude harness")
			}
			var mu sync.Mutex
			var logged strings.Builder
			e, err := New(Config{TurnTempRoot: testTurnTempRoot(t), TurnTempOwner: "test", Store: st, BaseURL: "http://127.0.0.1:1", ToolsFiles: t.TempDir(),
				Settings: settings.NewFiles(filepath.Dir(policy)), Personal: true, DoneGrace: 50 * time.Millisecond, RunGrace: time.Second,
				Logf: func(f string, a ...any) { mu.Lock(); fmt.Fprintf(&logged, f+"\n", a...); mu.Unlock() },
				Wire: func(_, baseURL string, _ Access) (Launch, error) {
					env, args := h.Wire(baseURL)
					return Launch{Path: claude, Args: args, Env: append(os.Environ(), "RESULT="+tc.result), SetEnv: env}, nil
				}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { e.StopAll(); st.Close() })
			turn, err := e.Start(Request{Harness: "claude", Folder: folder, Prompt: "hi"})
			if err != nil {
				t.Fatalf("Start: %v", err)
			}
			<-turn.Done()
			list, err := st.Turns(store.TurnQuery{Limit: 2})
			if err != nil || len(list.Turns) != 1 {
				t.Fatalf("Turns: %d turns, %v", len(list.Turns), err)
			}
			if got := list.Turns[0]; got.State != tc.state || got.Error != tc.why {
				t.Errorf("turn %s (%q), want %s (%q)", got.State, got.Error, tc.state, tc.why)
			}
			mu.Lock()
			defer mu.Unlock()
			if tc.lingers && !strings.Contains(logged.String(), "run.lingered") {
				t.Errorf("no run.lingered line in the log:\n%s", logged.String())
			}
		})
	}
}
