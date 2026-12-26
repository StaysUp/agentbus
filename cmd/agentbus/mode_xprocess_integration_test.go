//go:build integration

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/testwait"
)

// What a remote turn may do is its agent's key's lines, and its mode only where
// its edits land, with control and the runner two processes: a Copy agent's key
// forbids an apply, a Direct agent's does not, each reads the other's session,
// and the turn in a copy closes no workspace but its own.
func TestXProcModeReachesTheRemoteTurn(t *testing.T) {
	t.Parallel()
	x := startServer(t, "claude")
	report, release := filepath.Join(t.TempDir(), "report"), filepath.Join(t.TempDir(), "release")
	x.setAgentEnv("ABTEST_FAKE_OUT="+report, "ABTEST_FAKE_WAIT="+release, "ABTEST_FAKE_STDOUT=done")
	x.addRunner("far", t.TempDir())
	fs := x.folders()

	// as calls control's API with a turn's token, as its agent's tools do.
	as := func(tok, method, path string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, x.base+path, strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	// turn starts a held turn on the far runner and answers its session, its
	// workspace and its token, once the agent has it.
	turn := func(agent string, isolate bool) (session, workspace, tok string) {
		t.Helper()
		os.Remove(report)
		os.Remove(release)
		code, st := x.startTurnX(map[string]any{"agent": agent, "folder_ref": fs[0].Ref, "machine": fs[0].Machine,
			"prompt": "hello", "isolate": isolate})
		if code/100 != 2 || st.Turn == "" {
			t.Fatalf("start turn: %d %+v", code, st)
		}
		var rep fakeReport
		testwait.Until(t, "the turn's tool server report", func() bool {
			raw, err := os.ReadFile(report)
			return err == nil && json.Unmarshal(raw, &rep) == nil && rep.ToolsToken != ""
		})
		code, raw := x.get("/api/v0/sessions/" + st.Session)
		var view struct {
			Session struct {
				Workspace string `json:"workspace"`
				Mode      string `json:"mode"`
			} `json:"session"`
		}
		if code != 200 || json.Unmarshal(raw, &view) != nil || view.Session.Workspace == "" {
			t.Fatalf("the session: %d %s", code, raw)
		}
		return st.Session, view.Session.Workspace, rep.ToolsToken
	}
	// end lets the held turn go and waits for its run.ended on control.
	end := func(session string) {
		t.Helper()
		if err := os.WriteFile(release, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		testwait.Until(t, "the turn's run.ended on control", func() bool {
			code, raw := x.get("/api/v0/sessions/" + session + "/events")
			var page struct{ Events []event.Event }
			if code != 200 || json.Unmarshal(raw, &page) != nil {
				return false
			}
			for _, e := range page.Events {
				if e.Kind == event.RunEnded {
					return true
				}
			}
			return false
		})
	}

	copier, lead := saveAgentOf(t, x, "Copier", "copy"), saveAgentOf(t, x, "Lead", "direct")
	copySession, copyWS, copyTok := turn(copier, true)
	line := keyOfAgent(t, x, copier) + " forbid applyWorkspace"
	if code, out := as(copyTok, "POST", "/api/v0/workspaces/"+copyWS+"/apply"); code != 403 || !strings.Contains(out, line) {
		t.Fatalf("the Copy agent's apply of its own copy: %d %s, want 403 by %q", code, out, line)
	}
	end(copySession)

	directSession, directWS, directTok := turn(lead, false)
	if code, out := as(directTok, "GET", "/api/v0/sessions/"+copySession); code != 200 {
		t.Fatalf("the Direct turn reads a session on its machine: %d %s", code, out)
	}
	// Its key allows an apply, of a workspace its session did not make too.
	if code, out := as(directTok, "POST", "/api/v0/workspaces/"+copyWS+"/apply"); code == 403 {
		t.Fatalf("the Direct turn's apply of a copy: %d %s", code, out)
	}
	end(directSession)

	// A turn in a copy reads another session, and closes no workspace but its own.
	again, _, tok := turn(copier, true)
	if code, out := as(tok, "GET", "/api/v0/sessions/"+directSession); code != 200 {
		t.Fatalf("the Copy turn reads the Direct one's session: %d %s", code, out)
	}
	if code, out := as(tok, "POST", "/api/v0/workspaces/"+directWS+"/close"); code != 403 || !strings.Contains(out, "changes only its own copy") {
		t.Fatalf("the Copy turn closes the folder's workspace: %d %s, want 403", code, out)
	}
	end(again)
}
