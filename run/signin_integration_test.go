//go:build integration

package run

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/redact"
	"github.com/staysup/agentbus/store"
)

// expiredLine is the line Claude Code ended a turn in the box on the person's own
// login with once its token ran out (seen 2026-12-28 on Linux, #545).
const expiredLine = "OAuth access token has expired. Re-authenticate to continue."

// expiredClaude is a stand-in claude that ends its turn as Claude Code did
// then: its result object with is_error and that line, and exit 1.
const expiredClaude = `printf '%s\n' '{"type":"result","subtype":"success","is_error":true,"result":"` + expiredLine + `"}'; exit 1`

// signInEngine is an engine whose turns run script, a stand-in claude,
// with agents' homes, named machine on control ("" names none). The script is a file of its own that ignores
// its arguments: a turn on its home's login puts claude's --settings first.
func signInEngine(t *testing.T, script, machine string) (*Engine, *store.Store) {
	t.Helper()
	t.Setenv("HOME", realDir(t))
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	made := realDir(t)
	standIn := filepath.Join(realDir(t), "claude")
	if err := os.WriteFile(standIn, []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return scriptEngine(t, script, func(c *Config) {
		c.Wire = func(string, string, Access) (Launch, error) { return Launch{Path: standIn}, nil }
		c.AgentHomes, c.HomesMade = filepath.Join(realDir(t), "agents"), filepath.Join(made, "homes-made")
		if machine != "" {
			c.RunnerName = func() string { return machine }
		}
	})
}

// signedInHome makes agent's home in e hold a stand-in of claude's own
// login file, as one signed in there would, and returns the home.
func signedInHome(t *testing.T, e *Engine, agent ids.AgentID) string {
	t.Helper()
	home, why := e.homes().Make(agent)
	if why != "" {
		t.Fatal(why)
	}
	claude, _ := harness.Get("claude")
	f := filepath.Join(home, claude.Info().HomeLogin.Files[0])
	if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte("AGENT"), 0o600); err != nil {
		t.Fatal(err)
	}
	return home
}

// recorded is want as the record keeps an error: with every
// credential this process handled hidden. It hides none of these sentences
// (harness.TestTheHomeSignInLineIsShownWhole).
func recorded(want string) string { return redact.String(want) }

// endedTurn starts req, a claude turn in a folder of its own, and returns
// it as the record lists it once it ended.
func endedTurn(t *testing.T, e *Engine, st *store.Store, req Request) store.Turn {
	t.Helper()
	req.Harness, req.Folder, req.Prompt = "claude", realDir(t), "hi"
	turn, err := e.Start(req)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	<-turn.Done()
	list, err := st.Turns(store.TurnQuery{Session: turn.Session, Limit: 2})
	if err != nil || len(list.Turns) != 1 {
		t.Fatalf("Turns: %d turns, %v, want the one turn", len(list.Turns), err)
	}
	return list.Turns[0]
}

// #933: a turn on the machine's login whose token ran out names the tool, the
// machine and the tool's own login command, and then says what the tool said. AgentBus wrote it, so the error's author is not the
// turn, and its kind tells the turn list to show it over the vendor's refusal.
func TestTurnWhoseSignInRanOutSaysWhatToDo(t *testing.T) {
	for _, c := range []struct {
		name, machine, want string
	}{
		{"named machine", "build-box", "Claude Code's login on build-box no longer works. Run `claude auth login` there, then send again. Claude Code said: " + expiredLine},
		{"unnamed machine", "", "Claude Code's login on the machine that runs it no longer works. Run `claude auth login` there, then send again. Claude Code said: " + expiredLine},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, st := signInEngine(t, expiredClaude, c.machine)
			got := endedTurn(t, e, st, Request{OwnLogin: true})
			if want := recorded(c.want); got.State != store.RunFailed || got.Error != want {
				t.Fatalf("state %s, error\n%q\nwant\n%q", got.State, got.Error, want)
			}
			if got.ErrorOf == nil || got.ErrorOf.Author != event.ErrorAgentBus || got.ErrorOf.Kind != event.WhyLogin {
				t.Errorf("the error is by %+v, want AgentBus, of kind login", got.ErrorOf)
			}
			if !strings.Contains(got.ErrorTail, expiredLine) {
				t.Errorf("error tail %q, want the tool's line, whole", got.ErrorTail)
			}
		})
	}
}

// A turn on its agent home's own login whose token ran out says where that
// home's login line is, not the tool's command, which would log in the person.
func TestHomeLoginTurnWhoseSignInRanOutSaysWhereTheLineIs(t *testing.T) {
	const agent = ids.AgentID("a_0123456789abcdef")
	e, st := signInEngine(t, expiredClaude, "build-box")
	signedInHome(t, e, agent)
	got := endedTurn(t, e, st, Request{OwnLogin: true, AgentHome: true, AgentID: agent})
	want := recorded("Claude Code's login for this agent on build-box no longer works. Copy the login line from the agent's page in the cockpit, under Logins, and run it there, then send again in a minute. Claude Code said: " + expiredLine)
	if got.State != store.RunFailed || got.Error != want {
		t.Fatalf("state %s, error\n%q\nwant\n%q", got.State, got.Error, want)
	}
	if got.ErrorOf.Content() {
		t.Errorf("the error's author is %q, want AgentBus", got.ErrorOf.Author)
	}
}

// A login that ran out in a turn while the kernel stopped a process: the error is
// the login's alone, and what the kernel did is in the error's tail, since
// the two are too long for one line.
func TestALoginThatRanOutIsSaidAlone(t *testing.T) {
	e, st := signInEngine(t, expiredClaude, "build-box")
	var calls atomic.Int64
	e.cfg.MemoryKills = func() (int64, bool) { return calls.Add(1), true }
	got := endedTurn(t, e, st, Request{OwnLogin: true})
	if want := "Claude Code said: " + expiredLine; !strings.HasSuffix(got.Error, want) || len(got.Error) > event.ErrorLineMax {
		t.Errorf("error, %d bytes: %q, want it to end with %q", len(got.Error), got.Error, want)
	}
	if note := memoryNote(1, 2, true); !strings.Contains(got.ErrorTail, note) || !strings.Contains(got.ErrorTail, expiredLine) {
		t.Errorf("error tail %q, want the vendor's line and %q", got.ErrorTail, note)
	}
}

// On a key the cure is the key, never a login.
func TestKeyTurnWhoseToolSaysItRanOutNamesTheKey(t *testing.T) {
	e, st := signInEngine(t, expiredClaude, "build-box")
	got := endedTurn(t, e, st, Request{Access: "api", StandIn: "abs_standin"})
	want := recorded("The Anthropic API key Claude Code used on build-box was refused. Set it again on the Models page in the cockpit, then send again. Claude Code said: " + expiredLine)
	if got.State != store.RunFailed || got.Error != want {
		t.Fatalf("state %s, error\n%q\nwant\n%q", got.State, got.Error, want)
	}
}
