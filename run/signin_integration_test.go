//go:build integration

package run

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/redact"
	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/wall"
	"github.com/staysup/agentbus/wall/walltest"
)

// expiredLine is the line Claude Code ended a boxed turn on the person's own
// login with once its token ran out (seen 2026-12-28 on Linux, #545).
const expiredLine = "OAuth access token has expired. Re-authenticate to continue."

// expiredClaude is a stand-in claude that ends its turn as Claude Code did
// then: its result object with is_error and that line, and exit 1.
const expiredClaude = `printf '%s\n' '{"type":"result","subtype":"success","is_error":true,"result":"` + expiredLine + `"}'; exit 1`

// signInEngine is an engine whose turns run script, a stand-in claude, in a
// wall (build: passWall, or a real one), with agents' homes, named machine
// on control ("" names none). The script is a file of its own that ignores
// its arguments: a turn on its home's login puts claude's --settings first.
func signInEngine(t *testing.T, script, machine string, build func(Wall, []string) ([]string, string, error), env func([]string) []string) (*Engine, *store.Store) {
	t.Helper()
	t.Setenv("HOME", realDir(t))
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	made := realDir(t)
	standIn := filepath.Join(realDir(t), "claude")
	if err := os.WriteFile(standIn, []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return wallEngineEnv(t, script, build, env, func(c *Config) {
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

// recorded is want as the record keeps an error: with what looks like a
// secret hidden (event.Redacted). It hides none of these sentences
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
// machine and the tool's own login command, in the box and out of it, and then
// says what the tool said. AgentBus wrote it, so the error's author is not the
// turn, and its kind tells the turn list to show it over the vendor's refusal.
func TestTurnWhoseSignInRanOutSaysWhatToDo(t *testing.T) {
	for _, c := range []struct {
		name, machine, want string
		boxed               bool
	}{
		{"boxed", "build-box", "Claude Code's login on build-box no longer works. Run `claude auth login` there, then send again. Claude Code said: " + expiredLine, true},
		{"no box", "build-box", "Claude Code's login on build-box no longer works. Run `claude auth login` there, then send again. Claude Code said: " + expiredLine, false},
		{"unnamed machine", "", "Claude Code's login on the machine that runs it no longer works. Run `claude auth login` there, then send again. Claude Code said: " + expiredLine, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, st := signInEngine(t, expiredClaude, c.machine, passWall, nil)
			got := endedTurn(t, e, st, Request{Boxed: c.boxed, OwnLogin: true})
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
	for _, boxed := range []bool{true, false} {
		e, st := signInEngine(t, expiredClaude, "build-box", passWall, nil)
		signedInHome(t, e, agent)
		got := endedTurn(t, e, st, Request{Boxed: boxed, OwnLogin: true, AgentHome: true, AgentID: agent})
		want := recorded("Claude Code's login for this agent on build-box no longer works. Copy the login line from the agent's page in the cockpit, under Logins, and run it there, then send again in a minute. Claude Code said: " + expiredLine)
		if got.State != store.RunFailed || got.Error != want {
			t.Fatalf("boxed %v: state %s, error\n%q\nwant\n%q", boxed, got.State, got.Error, want)
		}
		if got.ErrorOf.Content() {
			t.Errorf("boxed %v: the error's author is %q, want AgentBus", boxed, got.ErrorOf.Author)
		}
	}
}

// A login that ran out in a turn while the kernel stopped a process: the error is
// the login's alone, and what the kernel did is in the error's tail, since
// the two are too long for one line.
func TestALoginThatRanOutIsSaidAlone(t *testing.T) {
	e, st := signInEngine(t, expiredClaude, "build-box", passWall, nil)
	var calls atomic.Int64
	e.cfg.MemoryKills = func() (int64, bool) { return calls.Add(1), true }
	got := endedTurn(t, e, st, Request{Boxed: true, OwnLogin: true})
	if want := "Claude Code said: " + expiredLine; !strings.HasSuffix(got.Error, want) || len(got.Error) > event.ErrorLineMax {
		t.Errorf("error, %d bytes: %q, want it to end with %q", len(got.Error), got.Error, want)
	}
	if note := memoryNote(1, 2, true); !strings.Contains(got.ErrorTail, note) || !strings.Contains(got.ErrorTail, expiredLine) {
		t.Errorf("error tail %q, want the vendor's line and %q", got.ErrorTail, note)
	}
}

// On a key the cure is the key, never a login.
func TestKeyTurnWhoseToolSaysItRanOutNamesTheKey(t *testing.T) {
	e, st := signInEngine(t, expiredClaude, "build-box", passWall, nil)
	got := endedTurn(t, e, st, Request{Boxed: true, Access: "api", StandIn: "abs_standin"})
	want := recorded("The Anthropic API key Claude Code used on build-box was refused. Set it again on the Models page in the cockpit, then send again. Claude Code said: " + expiredLine)
	if got.State != store.RunFailed || got.Error != want {
		t.Fatalf("state %s, error\n%q\nwant\n%q", got.State, got.Error, want)
	}
}

// A guard, not a fix (#545): in a real wall, a turn on its agent home's own
// login can renew that login as Claude Code does, so a login that no longer
// works there really ended. A stand-in makes a lock file and a
// temp file with a random name in the home's config folder, and renames it
// onto .credentials.json. Never a real login: the home and its file are the
// test's own. With the real srt, as TestOwnLoginWallRealSrt; set
// AGENTBUS_WALL_REQUIRED=1 to fail where it cannot run.
func TestGuardHomeLoginRenewsInARealWall(t *testing.T) {
	if !walltest.Beside(t) {
		return
	}
	if p := wall.Probe(context.Background(), exec.LookPath, os.Environ()); p.Problem != "" {
		if os.Getenv("AGENTBUS_WALL_REQUIRED") != "" {
			t.Fatalf("srt cannot build a wall here: %s", p.Problem)
		}
		t.Skipf("srt cannot build a wall here: %s", p.Problem)
	}
	const agent = ids.AgentID("a_0123456789abcdef")
	script := `d=$PWD; cd "$CLAUDE_CONFIG_DIR" && : > .credentials.json.lock && tmp=$(mktemp .credentials.json.tmp.XXXXXXXX) && ` +
		`echo RENEWED > "$tmp" && mv "$tmp" .credentials.json && echo done > "$d/done"`
	build, env := realSrt(t)
	e, st := signInEngine(t, script, "build-box", build, env)
	home := signedInHome(t, e, agent)
	folder := realDir(t)
	turn, err := e.Start(Request{Harness: "claude", Folder: folder, Prompt: "hi", Boxed: true,
		OwnLogin: true, AgentHome: true, AgentID: agent})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	<-turn.Done()
	if _, err := os.Stat(filepath.Join(folder, "done")); err != nil {
		t.Fatalf("the stand-in did not renew the home's login: %v\n%s", err, turnRecord(t, st, turn.ID))
	}
	cfg := filepath.Join(home, ".claude")
	if b, _ := os.ReadFile(filepath.Join(cfg, ".credentials.json")); string(b) != "RENEWED\n" {
		t.Errorf("the home's login file holds %q, want the renewed one", b)
	}
	if _, err := os.Stat(filepath.Join(cfg, ".credentials.json.lock")); err != nil {
		t.Errorf("the lock file: %v", err)
	}
}
