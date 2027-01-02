//go:build integration

package main

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/packages/packagestest"
	"github.com/staysup/agentbus/testwait"
)

// With control and a runner two processes and own replay off, a session's tool resumes
// its conversation while the rules above its agent stay as they were when it began, and
// a changed rule starts a new one, told by the flag. What it began with is read from
// control's record, so a runner that restarted in between knows it too.
func TestXProcRulesDecideWhetherAConversationIsResumed(t *testing.T) {
	t.Parallel()
	x := startServer(t)
	report := filepath.Join(t.TempDir(), "report")
	// Each conversation has an id of its own, as a real tool's has: the runner that
	// restarts for the second one hands its agent the new id.
	conv := ""
	converse := func(id string) {
		conv = id
		x.setAgentEnv(`ABTEST_FAKE_STDOUT={"type":"result","session_id":"` + id + `"}` + "\n")
	}
	x.setAgentEnv("ABTEST_FAKE_OUT=" + report)
	converse("0b5b9a7e-1111-4222-8333-444455556666")
	x.runnerArgs = append(x.runnerArgs, "-replay=false")
	folder := realTemp(t)
	x.addRunner("far", folder)
	f := x.folders()[0]
	team, teamKey := keyBelow(t, x, x.tok, "team")
	setRules := func(text string) {
		t.Helper()
		var k struct{ Version int }
		if code, raw := x.get("/api/v0/keys/" + team); code != 200 || json.Unmarshal(raw, &k) != nil {
			t.Fatalf("the key: %d %s", code, raw)
		}
		if code, raw := x.do("PATCH", "/api/v0/keys/"+team, map[string]any{"version": k.Version, "rules": text}); code != 200 {
			t.Fatalf("its rules: %d %s", code, raw)
		}
	}
	setRules("Rule one.")
	code, raw := doAs(t, x, teamKey, "POST", "/api/v0/agents", packagestest.Fields(map[string]any{"harness": "claude", "name": "Builder",
		"access": "subscription", "mode": "direct", "home": "person", "description": "Builds what is asked."}))
	var agent struct{ ID string }
	if code != 201 || json.Unmarshal(raw, &agent) != nil {
		t.Fatalf("the agent: %d %s", code, raw)
	}
	session := ""
	for i, s := range []struct {
		rule    string
		restart bool
		resumes bool
	}{{rule: "Rule one."}, {rule: "Rule one.", restart: true, resumes: true}, {rule: "Rule two.", restart: true}, {rule: "Rule two.", resumes: true}, {rule: ""}} {
		setRules(s.rule)
		if s.restart {
			_ = x.runnerCmd(t, "far").Process.Signal(syscall.SIGTERM)
			testwait.Recv2(t, "the runner to stop", x.runnerDone["far"])
			if !s.resumes {
				converse("0b5b9a7e-1111-4222-8333-777788889999")
			}
			x.runRunnerAt(x.base, "far", x.runnerHomes["far"], folder)
		}
		body := map[string]any{"session": session, "prompt": "go on"}
		if session == "" {
			body = map[string]any{"folder_ref": f.Ref, "agent": agent.ID, "prompt": "go on"}
		}
		code, st := x.startTurnX(body)
		if code/100 != 2 {
			t.Fatalf("turn %d: %d %+v", i+1, code, st)
		}
		x.waitTurnEnd(st.Turn, "completed")
		session = st.Session
		args := readReport(t, report).Args
		given := strings.Join(args, "\n")
		if slices.Contains(args, conv) != s.resumes {
			t.Errorf("turn %d: resumes %v, want %v: %q", i+1, !s.resumes, s.resumes, args)
		}
		var told string
		for _, ev := range x.sessionEvents(session) {
			if ev.Turn == st.Turn && ev.Kind == event.ContextAdded {
				for _, p := range ev.Added {
					if p.Kind == event.AddedInstructions {
						told += p.Text + "\n"
					}
				}
			}
		}
		for where, text := range map[string]string{"what the tool was given": given, "the record": told} {
			want := 0
			if s.rule != "" && !s.resumes {
				want = 1
			}
			if strings.Count(text, "Rule ") != want || want == 1 && !strings.Contains(text, s.rule) || strings.Contains(text, "Builds what is asked.") == s.resumes {
				t.Errorf("turn %d, %s: %q", i+1, where, text)
			}
		}
	}
}
