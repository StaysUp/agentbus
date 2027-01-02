//go:build integration

package run

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

func realDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// scriptEngine is an engine whose every harness runs script in sh, with
// each of more applied to its Config before the engine is made.
func scriptEngine(t *testing.T, script string, more ...func(*Config)) (*Engine, *store.Store) {
	t.Helper()
	path := filepath.Join(t.TempDir(), settings.PolicyFile)
	writePerm(t, path, "")
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{TurnTempRoot: testTurnTempRoot(t), TurnTempOwner: "test", Store: st, BaseURL: "http://127.0.0.1:1", ToolsFiles: t.TempDir(), Settings: settings.NewFiles(filepath.Dir(path)),
		Wire: func(string, string, Access) (Launch, error) {
			return Launch{Path: "/bin/sh", Args: []string{"-c", script, "sh"}}, nil
		},
		RunLog: func(_ string, b []byte) {
			runLogMu.Lock()
			runLog.Write(b)
			runLogMu.Unlock()
		}}
	for _, m := range more {
		m(&cfg)
	}
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.StopAll(); st.Close() })
	return e, st
}

// runLog is what scriptEngine's turns printed (Config.RunLog), for a test
// to say why a turn did not run to its end.
var (
	runLogMu sync.Mutex
	runLog   bytes.Buffer
)

// turnRecord is the turn's events and what its child printed, for a
// failure message.
func turnRecord(t *testing.T, st *store.Store, turn string) string {
	t.Helper()
	var b strings.Builder
	recs, _ := st.After(0, store.Filter{Turn: turn}, 100)
	for _, r := range recs {
		fmt.Fprintf(&b, "%s %s\n", r.Kind, r.Data)
	}
	runLogMu.Lock()
	defer runLogMu.Unlock()
	fmt.Fprintf(&b, "its output:\n%s", runLog.String())
	return b.String()
}

// turnStarted is the first turn.started of the turn.
func turnStarted(t *testing.T, st *store.Store, turn string) event.Event {
	t.Helper()
	recs, err := st.After(0, store.Filter{Turn: turn}, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		if r.Kind == event.TurnStarted {
			var e event.Event
			if err := json.Unmarshal(r.Data, &e); err != nil {
				t.Fatal(err)
			}
			return e
		}
	}
	t.Fatalf("turn %s has no turn.started", turn)
	return event.Event{}
}

// Every harness's turn records level direct alone, and runs with the
// vendor's own sandbox off, but in a folder that holds AgentBus's data.
func TestEveryTurnRecordsDirect(t *testing.T) {
	for _, h := range harness.All() {
		name := h.Info().Name
		t.Run(name, func(t *testing.T) {
			t.Setenv("HOME", realDir(t))
			// Looked up before HOME (#408).
			t.Setenv("CLAUDE_CONFIG_DIR", "")
			t.Setenv("CODEX_HOME", "")
			e, st := scriptEngine(t, argsScript+` > args`)
			off := map[string]string{"claude": `{"sandbox":{"enabled":false}}`, "codex": "danger-full-access"}
			for _, data := range []bool{false, true} {
				folder := realDir(t)
				e.cfg.Protect = nil
				if data {
					e.cfg.Protect = []string{filepath.Join(folder, "token")}
				}
				turn, err := e.Start(Request{Harness: name, Folder: folder, Prompt: "hi"})
				if err != nil {
					t.Fatalf("Start: %v", err)
				}
				<-turn.Done()
				if ts := turnStarted(t, st, turn.ID); ts.Wall == nil || ts.Wall.Level != WallDirect || ts.Wall.Engine != "" || ts.Wall.Settings != "" {
					t.Errorf("the turn recorded wall %+v, want level direct alone", ts.Wall)
				}
				b, _ := os.ReadFile(filepath.Join(folder, "args"))
				isOff := strings.Contains(string(b), `"sandbox":{"enabled":false}`) || strings.Contains(string(b), "danger-full-access")
				if _, has := off[name]; isOff != (has && !data) {
					t.Errorf("in a folder that holds AgentBus's data %v, the vendor sandbox is off %v:\n%s", data, isOff, b)
				}
				if name != "codex" && strings.Contains(string(b), "--sandbox") {
					t.Errorf("%s got a --sandbox of its own:\n%s", name, b)
				}
			}
		})
	}
}
