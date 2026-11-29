//go:build integration

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	engine "github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// A shell turn runs its own line and nothing else. Continuing a session with
// an earlier turn on another harness, the engine hands a turn the earlier
// conversation as context; a shell turn must not run it (review P1,
// 2026-11-28: the shell ran an earlier prompt as commands and exited 2).
func TestShellTurnRunsOnlyItsOwnPrompt(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home, launch, folder, data := realTemp(t), realTemp(t), realTemp(t), realTemp(t)
	environ := []string{"PATH=/usr/bin:/bin", "HOME=" + home, launchDirEnv + "=" + launch}
	getenv := func(k string) string { return "" }
	st, err := store.Open(filepath.Join(realTemp(t), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	eng, err := engine.New(engine.Config{Store: st, BaseURL: "http://127.0.0.1:8787",
		Wire:     runWire(getenv, func() []string { return environ }, func(string) (string, error) { return self, nil }),
		Settings: settings.NewFiles(data), SystemDirs: func() []string { return nil }, Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	first, err := eng.Start(engine.Request{Harness: "claude", NewSession: "s1", Turn: "t_1", Folder: folder,
		Prompt: "echo from-the-earlier-turn; exit 7"})
	if err != nil {
		t.Fatal(err)
	}
	<-first.Done()
	tn, err := eng.Start(engine.Request{Session: "s1", Turn: "t_2", Harness: "shell", Access: "none", Prompt: "echo only-this"})
	if err != nil {
		t.Fatal(err)
	}
	end := tn.Ended()
	// The engine did hand the turn the earlier conversation, so this checks
	// something.
	recs, err := st.After(0, store.Filter{Turn: "t_2"}, 100)
	if err != nil {
		t.Fatal(err)
	}
	context := ""
	for _, r := range recs {
		var ev event.Event
		if json.Unmarshal(r.Data, &ev) == nil && ev.Kind == event.TurnStarted {
			context = ev.Context
		}
	}
	if context == "" {
		t.Fatal("the shell turn was given no earlier conversation, so this test checks nothing")
	}
	if end.ExitCode != 0 || end.Output != "only-this\n" {
		t.Fatalf("the shell turn ran more than its own line: exit %d, output %q", end.ExitCode, end.Output)
	}
}

// A shell turn's end is the end of all it started: a process its line left
// running is ended with it, as a command AgentBus ran always was (review P2,
// 2026-11-28: a descendant wrote a file after its shell turn had ended).
func TestShellTurnEndsWhatItStarted(t *testing.T) {
	launch, folder, data := realTemp(t), realTemp(t), realTemp(t)
	environ := []string{"PATH=/usr/bin:/bin", "HOME=" + realTemp(t), launchDirEnv + "=" + launch}
	st, err := store.Open(filepath.Join(realTemp(t), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	eng, err := engine.New(engine.Config{Store: st, BaseURL: "http://127.0.0.1:8787", RunGrace: time.Second,
		Wire:     runWire(func(string) string { return "" }, func() []string { return environ }, nil),
		Settings: settings.NewFiles(data), SystemDirs: func() []string { return nil }, Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(eng.StopAll)
	late := filepath.Join(folder, "late.txt")
	tn, err := eng.Start(engine.Request{Harness: "shell", Access: "none", NewSession: "s1", Turn: "t_1", Folder: folder,
		Prompt: "(sleep 2; echo late > late.txt) >/dev/null 2>&1 & echo started"})
	if err != nil {
		t.Fatal(err)
	}
	if end := tn.Ended(); end.ExitCode != 0 || end.Output != "started\n" {
		t.Fatalf("the shell turn: exit %d, output %q", end.ExitCode, end.Output)
	}
	time.Sleep(3 * time.Second)
	if _, err := os.Stat(late); err == nil {
		t.Fatal("a process the shell turn left running wrote after the turn ended")
	}
}
