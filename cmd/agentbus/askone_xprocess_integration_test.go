//go:build integration

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
)

// One call asks an agent, with control and a runner each a process of its own: a
// turn's POST /api/v0/turns with an agent and a prompt. The asked turn runs in
// the asker's own copy, folder or scratch, starts after the asker's turn ended,
// and its result reaches the asker once.
func TestXProcOneCallAsksAnAgent(t *testing.T) {
	t.Parallel()
	for _, place := range []string{"copy", "direct", "scratch"} {
		t.Run(place, func(t *testing.T) {
			t.Parallel()
			asked := filepath.Join(t.TempDir(), "asked")
			x := startServerEnv(t, nil, "claude")
			helper := boxAgent(t, x, "Helper", "")
			x.setAgentEnv(
				`ABTEST_FAKE_ASK={"agent":"Helper","prompt":"help"}`, "ABTEST_FAKE_ASK_ONE=1", "ABTEST_FAKE_ASKED="+asked,
				`ABTEST_FAKE_STDOUT={"type":"result","subtype":"success","result":"done","session_id":"fake-resume-1"}`)
			body := map[string]any{"agent": helper, "prompt": "ask someone"}
			if place == "scratch" {
				x.addRunner("far")
			} else {
				x.addRunner("far", t.TempDir())
				f := x.folders()[0]
				body["folder_ref"], body["machine"], body["isolate"] = f.Ref, f.Machine, place == "copy"
			}
			code, st := x.startTurnX(body)
			if code != 202 || st.Session == "" {
				t.Fatalf("the asker's turn: %d %+v", code, st)
			}
			waitFor(t, "the ask", func() bool { _, err := os.Stat(asked); return err == nil })
			session, turn := askedSession(t, asked)
			var heard []hearTurn
			waitFor(t, "the result in the asking session", func() bool { heard = x.heard(st.Session, turn); return len(heard) > 0 })
			// The turn that reads the result ends, and nothing else came.
			x.waitTurnEnd(heard[0].ID, "completed")
			if n, ons := len(x.turnsIn(st.Session)), len(x.onsOver(session)); n != 2 || ons != 1 {
				t.Errorf("the asker has %d turns and the asked session %d ons, want its own turn and one result, and one on", n, ons)
			}
			var home, at string
			var ended, started time.Time
			for _, e := range x.sessionEvents(st.Session) {
				switch {
				case e.Kind == event.SessionCreated:
					home = string(e.Workspace)
				case e.Kind == event.RunEnded && e.Turn == st.Turn:
					ended = e.Time
				}
			}
			for _, e := range x.sessionEvents(session) {
				switch {
				case e.Kind == event.SessionCreated:
					at = string(e.Workspace)
				case e.Kind == event.TurnStarted && e.Turn == turn:
					started = e.Time
				}
			}
			if ended.IsZero() || started.Before(ended) {
				t.Errorf("the asked turn started at %s, the asker's ended at %s", started, ended)
			}
			if home == "" || at != home {
				t.Errorf("the asked session works in %q, want the asker's %q", at, home)
			}
		})
	}
}
