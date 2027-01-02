//go:build integration

package run

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
)

// standInEngine is homeEngine (personal) whose every harness is a stand-in
// that writes its arguments, a line each, to argv and its stdin to stdin,
// and ignores both. It is a file of its own: a turn on its home's login puts
// claude's --settings first.
func standInEngine(t *testing.T) (e *Engine, argv, stdin string) {
	t.Helper()
	e, _, _ = homeEngine(t, true)
	d := realTemp(t)
	argv, stdin = filepath.Join(d, "argv"), filepath.Join(d, "stdin")
	standIn := filepath.Join(realTemp(t), "tool")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + argv + "'\ncat > '" + stdin + "'\n"
	if err := os.WriteFile(standIn, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	e.cfg.Wire = func(string, string, Access) (Launch, error) { return Launch{Path: standIn, Env: os.Environ()}, nil }
	return e, argv, stdin
}

// started says whether the stand-in ran, and with what arguments.
func started(argv string) ([]string, bool) {
	b, err := os.ReadFile(argv)
	return strings.Split(strings.TrimSpace(string(b)), "\n"), err == nil
}

// agy's resume is in the home its last run ran in. An agy turn after a run in
// the session's home (a turn in the box up to 0.7.8) gets the earlier turns
// as text, never a --conversation the home it runs in does not hold (found in
// review 2026-12-07, t_f7c527f2da15b3d4). One after a run in the person's home
// resumes there.
func TestAgyResumesOnlyFromTheHomeItRanIn(t *testing.T) {
	for i, c := range []struct {
		name              string
		lastInSessionHome bool
		wantResume        bool
	}{
		{"after a run in the session's home", true, false},
		{"after a run in the person's home", false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, argv, _ := standInEngine(t)
			session, folder := fmt.Sprintf("s%07d", i+1), realTemp(t)
			for _, ev := range []event.Event{
				{ID: "e1", Kind: event.TurnStarted, Session: session, Turn: "t_first", Harness: "agy", Folder: folder, Text: "first"},
				{ID: "e2", Kind: event.RunStarted, Session: session, Turn: "t_first", Hold: "hold_1", Harness: "agy", Folder: folder, OwnLogin: true, SessionHome: c.lastInSessionHome},
				{ID: "e3", Kind: event.RunEnded, Session: session, Turn: "t_first", Hold: "hold_1", Harness: "agy", Folder: folder, ResumeID: "conv-1"},
			} {
				if _, _, err := e.cfg.Store.Append(ev); err != nil {
					t.Fatal(err)
				}
			}
			turn, err := e.Start(Request{Harness: "agy", Folder: folder, Session: session, Made: true, Prompt: "next", OwnLogin: true})
			if err != nil {
				t.Fatalf("the turn did not start: %v", err)
			}
			<-turn.Done()
			args, ran := started(argv)
			if !ran {
				t.Fatal("the tool did not run")
			}
			if resumed := slices.Contains(args, "--conversation"); resumed != c.wantResume {
				t.Fatalf("--conversation in %q is %v, want %v", args, resumed, c.wantResume)
			}
			_, _, _, transcript, found, err := e.cfg.Store.TurnStart(session, turn.ID)
			if err != nil || !found {
				t.Fatalf("no turn.started: %v", err)
			}
			if transcript == c.wantResume {
				t.Fatalf("as text %v, want resume %v", transcript, c.wantResume)
			}
		})
	}
}

// #852: a session of an agent with its own home that ran on the person's
// login before 0.7.7. Its next turn is refused, saying where the login line
// is, and no tool starts. Once the home is signed in the conversation goes
// on: codex's, which ran in a folder of the turn's own and left no resume,
// from the earlier turns as text, and codex's and claude's from a run in the
// home by the vendor's own resume there.
func TestSessionOfAnAgentHomeGoesOnOnceSignedIn(t *testing.T) {
	const agent = ids.AgentID("a_0123456789abcdef")
	for i, c := range []struct {
		name, harness string
		ranInHome     ids.AgentID
		resume        string
		asText        bool
	}{{"codex, on a borrowed login", "codex", "", "", true}, {"codex, in the home", "codex", agent, "thread-1", false}, {"claude, in the home", "claude", agent, "0b5b9a7e-1111-4222-8333-444455556666", false}} {
		t.Run(c.name, func(t *testing.T) {
			e, argv, stdin := standInEngine(t)
			e.cfg.AgentHomes = filepath.Join(realTemp(t), "agents")
			session, folder := fmt.Sprintf("s%07d", i+11), realTemp(t)
			for _, ev := range []event.Event{
				{ID: "e1", Kind: event.TurnStarted, Session: session, Turn: "t_first", Harness: c.harness, Folder: folder, Text: "the first ask", AgentID: agent},
				{ID: "e2", Kind: event.RunStarted, Session: session, Turn: "t_first", Hold: "hold_1", Harness: c.harness, Folder: folder, OwnLogin: true, AgentHome: c.ranInHome, AgentID: agent},
				{ID: "e2a", Kind: event.ContextAdded, Session: session, Turn: "t_first", Added: []event.Added{{Kind: event.AddedInstructions, Text: contextText(turnText(session, placeText(folder, ""), false))}}},
				{ID: "e3", Kind: event.RunEnded, Session: session, Turn: "t_first", Hold: "hold_1", Harness: c.harness, Folder: folder, ResumeID: c.resume},
			} {
				if _, _, err := e.cfg.Store.Append(ev); err != nil {
					t.Fatal(err)
				}
			}
			h, _ := harness.Get(c.harness)
			next := func() (*Turn, error) {
				return e.Start(Request{Harness: c.harness, Folder: folder, Session: session, Made: true, Prompt: "next", OwnLogin: true,
					AgentHome: true, AgentID: agent})
			}
			want := NotSignedInHome(h.Info(), UnnamedMachine)
			if _, err := next(); err == nil || err.Error() != want {
				t.Fatalf("not signed in: %v; want refused with %s", err, want)
			}
			if args, ran := started(argv); ran {
				t.Fatalf("not signed in: the tool ran with %q", args)
			}
			signIn(t, e, agent, h.Info())
			turn, err := next()
			if err != nil {
				t.Fatalf("signed in: %v", err)
			}
			<-turn.Done()
			args, _ := started(argv)
			if c.resume != "" && slices.Contains(args, c.resume) == c.asText {
				t.Errorf("signed in: %q, resume %s, want it as text %v", args, c.resume, c.asText)
			}
			if b, err := os.ReadFile(stdin); c.asText && !strings.Contains(string(b)+strings.Join(args, "\n"), "the first ask") {
				t.Errorf("signed in: the prompt %q (%v) does not carry the earlier turn", b, err)
			}
		})
	}
}

// Finding 4 (2026-12-22), for every harness since #852: the first turn of a
// new agent home is refused, saying where its login line is, and the tool is
// never started. The tool's folder is made, so the runner's probe reports the
// home. A home that holds the tool's login file starts.
func TestNewAgentHomeFirstTurnRefusedWithTheWayOn(t *testing.T) {
	const agent = ids.AgentID("a_0123456789abcdef")
	for i, name := range []string{"agy", "claude", "codex"} {
		for j, signedIn := range []bool{false, true} {
			e, argv, _ := standInEngine(t)
			e.cfg.AgentHomes = filepath.Join(realTemp(t), "agents")
			home := filepath.Join(e.cfg.AgentHomes, string(agent))
			h, _ := harness.Get(name)
			if signedIn {
				signIn(t, e, agent, h.Info())
			}
			turn, err := e.Start(Request{Harness: name, Folder: realTemp(t), NewSession: fmt.Sprintf("s%07d", 31+2*i+j), Prompt: "hi", OwnLogin: true,
				AgentHome: true, AgentID: agent})
			if signedIn {
				if err != nil {
					t.Errorf("a signed-in %s home did not start: %v", name, err)
				} else {
					<-turn.Done()
				}
				continue
			}
			want := NotSignedInHome(h.Info(), UnnamedMachine)
			if err == nil || err.Error() != want {
				t.Fatalf("a new %s home's first turn: %v; want refused with %s", name, err, want)
			}
			if args, ran := started(argv); ran {
				t.Fatalf("a new %s home's first turn ran the tool with %q", name, args)
			}
			if fi, err := os.Stat(filepath.Join(home, h.Info().ConfigDir)); err != nil || !fi.IsDir() {
				t.Errorf("%s's folder in the new home: %v", name, err)
			}
		}
	}
}

// Finding 5 (2026-12-22), the macOS shape of DESIGN_login_folders 6a (agy
// 1.6.1, macOS 13.0.1, 2026-12-19): with HOME at an agent's home, agy finds
// no login Keychain and keeps its login in a file there. So a turn on that
// home's login starts, and the home gets no Keychains link. Not a live
// check: that is his, on the Mac.
func TestAgyHomeLoginNeedsNoKeychain(t *testing.T) {
	e, _, _ := standInEngine(t)
	e.cfg.AgentHomes = filepath.Join(realTemp(t), "agents")
	const agent = ids.AgentID("a_0123456789abcdef")
	agy, _ := harness.Get("agy")
	home := signIn(t, e, agent, agy.Info())
	turn, err := e.Start(Request{Harness: "agy", Folder: realTemp(t), NewSession: "s0000041", Prompt: "hi", OwnLogin: true,
		AgentHome: true, AgentID: agent})
	if err != nil {
		t.Fatalf("agy on its home's file login did not start: %v", err)
	}
	<-turn.Done()
	if _, err := os.Lstat(filepath.Join(home, "Library", "Keychains")); err == nil {
		t.Error("the agent's home got a Keychains link")
	}
}
