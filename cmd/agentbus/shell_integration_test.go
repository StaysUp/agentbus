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

	"github.com/staysup/agentbus/event"
	engine "github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// A shell turn runs its own line and nothing else. Continuing a session with
// an earlier turn on another harness, the engine once handed it the earlier
// conversation as context (review P1, 2026-11-28: the shell ran an earlier
// prompt as commands and exited 2). A turn with no model reads no
// conversation (continuity none). It is still one of the session's turns: the
// session's next turn continues from it, and sees what it ran (store.RanText),
// while the session's agent stays the turn before it's.
func TestShellTurnRunsOnlyItsOwnPrompt(t *testing.T) {
	t.Parallel()
	u := turnSuffix(t)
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
	eng, err := engine.New(engine.Config{Store: st, BaseURL: "http://127.0.0.1:8787", ToolsFiles: t.TempDir(), TurnTempRoot: t.TempDir() + "/ab", TurnTempOwner: "test",
		Wire:     runWire(getenv, func() []string { return environ }, func(string) (string, error) { return self, nil }, nil),
		Settings: settings.NewFiles(data), Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	first, err := eng.Start(engine.Request{Harness: "claude", NewSession: "s1", Turn: "t_1" + u, Folder: folder,
		Prompt: "echo from-the-earlier-turn; exit 7"})
	if err != nil {
		t.Fatal(err)
	}
	<-first.Done()
	// The session's agent, as POST /api/v0/turns records it at its first
	// agent's turn; the engine below the API records none.
	if _, err := st.SetSessionAgent("s1", "claude", "claude", time.Now()); err != nil {
		t.Fatal(err)
	}
	tn, err := eng.Start(engine.Request{Session: "s1", Turn: "t_2" + u, Harness: "shell", Access: "none", Prompt: "echo only-this"})
	if err != nil {
		t.Fatal(err)
	}
	end := tn.Ended()
	if end.ExitCode != 0 || end.Output != "only-this\n" {
		t.Fatalf("the shell turn ran more than its own line: exit %d, output %q", end.ExitCode, end.Output)
	}
	recs, err := st.After(0, store.Filter{Turn: "t_2" + u}, 100)
	if err != nil {
		t.Fatal(err)
	}
	var started, runStarted, ended *event.Event
	for _, r := range recs {
		var ev event.Event
		if json.Unmarshal(r.Data, &ev) != nil {
			continue
		}
		switch ev.Kind {
		case event.TurnStarted:
			started = &ev
		case event.RunStarted:
			runStarted = &ev
		case event.RunEnded:
			ended = &ev
		}
	}
	if started == nil || runStarted == nil || ended == nil {
		t.Fatalf("the shell turn's record: %+v %+v %+v", started, runStarted, ended)
	}
	if started.Context != "" || started.Continuity != engine.ByNone || runStarted.Continuity != engine.ByNone {
		t.Fatalf("the shell turn took part in the conversation: context %q, continuity %q and %q",
			started.Context, started.Continuity, runStarted.Continuity)
	}
	// Its output is on the record, where a screen reads it.
	if ended.Output != "only-this\n" || ended.OutputBytes != int64(len("only-this\n")) {
		t.Fatalf("the shell turn's run.ended output: %q %d", ended.Output, ended.OutputBytes)
	}
	// The session's next turn continues from the turn before it.
	c, err := st.Continuation("s1")
	if err != nil {
		t.Fatal(err)
	}
	if c.Harness != "claude" || !c.Ran {
		t.Fatalf("the session's continuation after a shell turn: %+v", c)
	}
	if h, err := st.SessionHarness("s1"); err != nil || h != "claude" {
		t.Fatalf("the session's agent after a shell turn: %q %v", h, err)
	}
	turns, err := st.SessionTurns("s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 2 || turns[0] != "t_2"+u || turns[1] != "t_1"+u {
		t.Fatalf("the turns own replay chains: %v", turns)
	}
	// The list carries how much it wrote; the single turn, what.
	list, err := st.Turns(store.TurnQuery{Session: "s1", Turn: "t_2" + u, Limit: 1})
	if err != nil || len(list.Turns) != 1 || list.Turns[0].OutputBytes != int64(len("only-this\n")) {
		t.Fatalf("the shell turn as the API lists it: %+v %v", list, err)
	}
	if out, err := st.TurnOutput("s1", "t_2"+u); err != nil || out != "only-this\n" {
		t.Fatalf("the shell turn's output: %q %v", out, err)
	}
	// The next turn of the agent, which would resume the vendor's
	// conversation (no own replay here): that conversation lacks the shell
	// turn, so it gets the earlier turns as text, the line's among them.
	if c.ResumeID == "" {
		t.Fatalf("the first turn left no resume id: %+v", c)
	}
	next, err := eng.Start(engine.Request{Session: "s1", Turn: "t_3" + u, Harness: "claude", Prompt: "what did it print?"})
	if err != nil {
		t.Fatal(err)
	}
	<-next.Done()
	if s := ranStarted(t, st, "t_3"+u); s.Continuity != engine.ByTranscript ||
		!strings.Contains(s.Context, "$ echo only-this") || !strings.Contains(s.Context, "only-this\n") {
		t.Fatalf("the agent's turn after the shell turn: continuity %q, context %q", s.Continuity, s.Context)
	}
}

// ranStarted is the turn.started of turn in st.
func ranStarted(t *testing.T, st *store.Store, turn string) event.Event {
	t.Helper()
	recs, err := st.After(0, store.Filter{Turn: turn}, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		var ev event.Event
		if json.Unmarshal(r.Data, &ev) == nil && ev.Kind == event.TurnStarted {
			return ev
		}
	}
	t.Fatalf("no turn.started of %s", turn)
	return event.Event{}
}

// A session whose only turns had no model has not run: its next turn on an
// agent is its first, and it gets those turns as text.
func TestShellTurnsAloneLeaveASessionUnrun(t *testing.T) {
	t.Parallel()
	u := turnSuffix(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	home, launch, folder, data := realTemp(t), realTemp(t), realTemp(t), realTemp(t)
	environ := []string{"PATH=/usr/bin:/bin", "HOME=" + home, launchDirEnv + "=" + launch}
	st, err := store.Open(filepath.Join(realTemp(t), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	eng, err := engine.New(engine.Config{Store: st, BaseURL: "http://127.0.0.1:8787", ToolsFiles: t.TempDir(), TurnTempRoot: t.TempDir() + "/ab", TurnTempOwner: "test",
		Wire:     runWire(func(string) string { return "" }, func() []string { return environ }, func(string) (string, error) { return self, nil }, nil),
		Settings: settings.NewFiles(data), Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	tn, err := eng.Start(engine.Request{Harness: "shell", Access: "none", NewSession: "s1", Turn: "t_1" + u, Folder: folder, Prompt: "echo hi"})
	if err != nil {
		t.Fatal(err)
	}
	<-tn.Done()
	c, err := st.Continuation("s1")
	if err != nil {
		t.Fatal(err)
	}
	if !c.Known || c.Ran || c.Harness != "" {
		t.Fatalf("a session with only a shell turn: %+v", c)
	}
	// The agent's first turn is still shown the line, as text before its
	// prompt.
	first, err := eng.Start(engine.Request{Harness: "claude", NewSession: "s1", Turn: "t_2" + u, Folder: folder, Prompt: "what ran?"})
	if err != nil {
		t.Fatal(err)
	}
	<-first.Done()
	if s := ranStarted(t, st, "t_2"+u); s.Continuity != engine.ByTranscript ||
		!strings.Contains(s.Context, "$ echo hi") || !strings.Contains(s.Context, "hi\n") {
		t.Fatalf("the agent's first turn after a line: continuity %q, context %q", s.Continuity, s.Context)
	}
}

// A shell turn's end is the end of all it started: a process its line left
// running is ended with it, as a command AgentBus ran always was (review P2,
// 2026-11-28: a descendant wrote a file after its shell turn had ended).
func TestShellTurnEndsWhatItStarted(t *testing.T) {
	t.Parallel()
	u := turnSuffix(t)
	launch, folder, data := realTemp(t), realTemp(t), realTemp(t)
	environ := []string{"PATH=/usr/bin:/bin", "HOME=" + realTemp(t), launchDirEnv + "=" + launch}
	st, err := store.Open(filepath.Join(realTemp(t), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	eng, err := engine.New(engine.Config{Store: st, BaseURL: "http://127.0.0.1:8787", ToolsFiles: t.TempDir(), TurnTempRoot: t.TempDir() + "/ab", TurnTempOwner: "test", RunGrace: time.Second,
		Wire:     runWire(func(string) string { return "" }, func() []string { return environ }, nil, nil),
		Settings: settings.NewFiles(data), Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(eng.StopAll)
	late := filepath.Join(folder, "late.txt")
	tn, err := eng.Start(engine.Request{Harness: "shell", Access: "none", NewSession: "s1", Turn: "t_1" + u, Folder: folder,
		Prompt: "sh -c 'sleep 100000; echo late > late.txt' >/dev/null 2>&1 & echo $! > pid.txt; echo started"})
	if err != nil {
		t.Fatal(err)
	}
	if end := tn.Ended(); end.ExitCode != 0 || end.Output != "started\n" {
		t.Fatalf("the shell turn: exit %d, output %q", end.ExitCode, end.Output)
	}
	// The process it left would run for a day: the turn's end ends it.
	b, err := os.ReadFile(filepath.Join(folder, "pid.txt"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		t.Fatalf("pid %q", b)
	}
	waitFor(t, "the process the shell turn left to end", func() bool { return syscall.Kill(pid, 0) != nil })
	if _, err := os.Stat(late); err == nil {
		t.Fatal("a process the shell turn left running wrote after the turn ended")
	}
}
