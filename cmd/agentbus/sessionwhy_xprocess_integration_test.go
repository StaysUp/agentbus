//go:build integration

package main

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/packages/packagestest"
)

// xWhy is what a session's row says of its next turn.
type xWhy struct {
	ID        string `json:"id"`
	Resumable bool   `json:"resumable"`
	Open      bool   `json:"open"`
	Why       string `json:"why"`
}

// whyOf reads session alone and in the list, which must agree.
func (x *xproc) whyOf(session string) xWhy {
	x.t.Helper()
	var one struct{ Session xWhy }
	var list struct{ Sessions []xWhy }
	if code, raw := x.get("/api/v0/sessions/" + session); code != 200 || json.Unmarshal(raw, &one) != nil {
		x.t.Fatalf("GET the session: %d %s", code, raw)
	}
	if code, raw := x.get("/api/v0/sessions"); code != 200 || json.Unmarshal(raw, &list) != nil {
		x.t.Fatalf("GET the sessions: %d %s", code, raw)
	}
	if !slices.Contains(list.Sessions, one.Session) {
		x.t.Errorf("the session alone is %+v, the list has %+v", one.Session, list.Sessions)
	}
	return one.Session
}

// wantWhy checks that session takes no more turns, that it says so in the very
// words a turn sent to it is refused with, and that the words hold part.
func (x *xproc) wantWhy(session, part string) {
	x.t.Helper()
	got := x.whyOf(session)
	code, raw := x.post("/api/v0/turns", map[string]any{"session": session, "prompt": "go on"})
	var no struct{ Error string }
	if code/100 != 4 || json.Unmarshal(raw, &no) != nil {
		x.t.Errorf("a turn sent to it: %d %s, want it refused", code, raw)
	}
	if got.Resumable || got.Why == "" || got.Why != no.Error || !strings.Contains(got.Why, part) || len(got.Why) > event.ErrorLineMax {
		x.t.Errorf("the session: %+v; a turn is refused with %q; want those words, with %q", got, no.Error, part)
	}
}

// TestXProcASessionSaysWhyItTakesNoMoreTurns: control and a runner of its own. For
// each cause a person can bring about, the session's row says why, in the words a
// send is refused with, and an event tells a client to read it again.
func TestXProcASessionSaysWhyItTakesNoMoreTurns(t *testing.T) {
	t.Parallel()
	clock := filepath.Join(t.TempDir(), "clock")
	x := startServerEnv(t, []string{"AGENTBUS_TEST_CLOCK_SKEW_FILE=" + clock})
	x.setAgentEnv(`ABTEST_FAKE_STDOUT={"type":"result","subtype":"success","result":"done","session_id":"fake-resume-1"}`)
	x.addRunner("laptop", folderWith(t))
	f := x.folders()[0]
	agent := func(tok, name string) string {
		t.Helper()
		code, raw := doAs(t, x, tok, "POST", "/api/v0/agents", packagestest.Fields(map[string]any{"home": "person", "name": name, "harness": "claude", "access": "subscription", "mode": "direct"}))
		var ag struct{ ID string }
		if code != http.StatusCreated || json.Unmarshal(raw, &ag) != nil {
			t.Fatalf("the agent %s: %d %s", name, code, raw)
		}
		return ag.ID
	}
	// ran is a session of agent that ran one turn and goes on.
	ran := func(agent string) string {
		t.Helper()
		session, _ := sessionIn(t, x, f)
		x.waitTurnEnd(lifeTurn(t, x, session, agent, "hi").Turn, "completed")
		waitFor(t, "the session to go on", func() bool { return !x.whyOf(session).Open })
		if got := x.whyOf(session); !got.Resumable || got.Why != "" {
			t.Fatalf("a session that goes on: %+v", got)
		}
		return session
	}

	// Its agent was saved in Copy mode by an earlier release. Control starts again
	// for it, so it comes before the stream is followed.
	copier := agent(x.tok, "Copier")
	ofCopier := ran(copier)
	x.leaveAsEarlier(&leftByEarlier{copyAgents: []ids.AgentID{ids.AgentID(copier)}})
	x.wantWhy(ofCopier, `Agent "Copier" was saved in a mode this version of AgentBus does not run on a folder`)

	heard := x.follow()
	tells := func(what string, is func(event.Event) bool) {
		t.Helper()
		waitFor(t, "the stream to tell of "+what, func() bool { return slices.ContainsFunc(heard(), is) })
	}

	// Its agent is removed. A command line, which is no agent's, still runs there.
	writer := agent(x.tok, "Writer")
	ofWriter := ran(writer)
	if code, raw := x.do("DELETE", "/api/v0/agents/"+writer, nil); code != http.StatusNoContent {
		t.Fatalf("remove the agent: %d %s", code, raw)
	}
	tells("the agent's removal", func(e event.Event) bool {
		return e.Kind == event.SettingsChanged && slices.Contains(e.Keys, writer+".removed")
	})
	x.wantWhy(ofWriter, "This session's agent was removed")
	x.waitTurnEnd(lifeTurn(t, x, ofWriter, "shell", "echo hi").Turn, "completed")

	// The key that made its agent ends.
	key, value := newKeyX(t, x)
	ofKeyed := ran(agent(value, "Keyed"))
	if code, raw := x.do("DELETE", "/api/v0/keys/"+key, nil); code != http.StatusNoContent {
		t.Fatalf("revoke the key: %d %s", code, raw)
	}
	tells("the key's end", func(e event.Event) bool { return e.Kind == event.KeyRevoked && e.KeyID == key })
	x.wantWhy(ofKeyed, "has ended")

	// Its folder is refused by the machine's check. A turn is taken, and ends with
	// the words. The runner is held until the session is made: once the check is
	// refused, a session there is refused too.
	laptop := x.runnerCmds["laptop"].Process
	if err := laptop.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	resume := sync.OnceFunc(func() { _ = laptop.Signal(syscall.SIGCONT) })
	defer resume()
	code, raw := x.post("/api/v0/workspaces", map[string]any{"folder": filepath.Join(t.TempDir(), "none"), "machine": f.Machine, "mode": "direct"})
	var made struct{ Result struct{ Workspace string } }
	if code != http.StatusAccepted || json.Unmarshal(raw, &made) != nil || made.Result.Workspace == "" {
		t.Fatalf("a workspace on a typed folder: %d %s", code, raw)
	}
	code, raw = x.post("/api/v0/sessions", map[string]any{"workspace": made.Result.Workspace})
	var refused struct{ Session string }
	if code != http.StatusCreated || json.Unmarshal(raw, &refused) != nil {
		t.Fatalf("a session there: %d %s", code, raw)
	}
	resume()
	sent := lifeTurn(t, x, refused.Session, "claude", "hi")
	tells("the turn's end", func(e event.Event) bool { return e.Kind == event.TurnEnded && e.Turn == sent.Turn })
	_, ended := x.turnOf(sent.Turn)
	if got := x.whyOf(refused.Session); got.Resumable || got.Why != ended || !strings.Contains(ended, "the folder does not exist on the chosen machine") {
		t.Errorf("the session: %+v; its turn ended with %q", got, ended)
	}

	// Its machine is removed.
	ofMachine := ran("claude")
	x.stopRunner("laptop")
	x.removeStopped(clock, f.Machine, 2*time.Minute)
	tells("the machine's removal", func(e event.Event) bool { return e.Kind == event.RunnerRemoved && e.Runner == f.Machine })
	x.wantWhy(ofMachine, `this session belongs to the machine "laptop", which was removed`)
}
