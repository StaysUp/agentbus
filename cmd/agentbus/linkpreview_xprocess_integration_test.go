//go:build integration

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
)

// Symlink transitions created on a separate runner reach control's turn
// review routes (/turns/{id}/changes, /turns/{id}/record), workspace apply
// previews (both fresh and stored), and land intact on apply (#317).
func TestXProcLinkPreviewAndReview(t *testing.T) {
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "config.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("old-target", filepath.Join(folder, "retarget")); err != nil {
		t.Fatal(err)
	}
	x := &xproc{t: t, bin: agentbusBinary(t), serverHome: t.TempDir()}
	loginFake(t)
	env := append(os.Environ(), "AGENTBUS_HOME="+x.serverHome)
	addr := x.spawn(t, "server", []string{"server", "-listen", "127.0.0.1:0", "-replay=false"}, env, reListening)
	x.base, x.tok = "http://"+addr, readToken(t, x.serverHome)
	x.setAgentEnv(
		"ABTEST_FAKE_SYMLINK=config.json=../../.aws/credentials;retarget=new-target;added=added-target",
		`ABTEST_FAKE_STDOUT={"type":"result","session_id":"link-test","result":"done"}`,
	)
	runnerHome := t.TempDir()
	signInRunner(t, x.base, x.tok, runnerHome, "far")
	fakeDir := fakeAgentDir(t)
	runnerEnv := append(os.Environ(), "AGENTBUS_HOME="+runnerHome,
		"PATH="+fakeDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"ABTEST_FAKE_AGENT=1", "ANTHROPIC_BASE_URL=", "OPENAI_BASE_URL=", "CODEX_HOME="+t.TempDir())
	runnerEnv = append(runnerEnv, x.agentEnv...)
	x.spawn(t, "runner:far", []string{"runner", "-server", x.base, "-name", "far", "-folder", folder, "-replay=false"}, runnerEnv, reRunnerReady)
	x.waitFolders(1)
	f := x.folders()[0]
	code, raw := x.post("/api/v0/workspaces", map[string]any{"machine": f.Machine, "folder_ref": f.Ref})
	var ws struct {
		Workspace string `json:"workspace"`
	}
	if code != 201 || json.Unmarshal(raw, &ws) != nil {
		t.Fatalf("workspace: %d %s", code, raw)
	}
	code, raw = x.post("/api/v0/sessions", map[string]any{"workspace": ws.Workspace})
	var session struct {
		Session string `json:"session"`
	}
	if code != 201 || json.Unmarshal(raw, &session) != nil {
		t.Fatalf("session: %d %s", code, raw)
	}
	code, turn := x.startTurnX(map[string]any{"session": session.Session, "agent": "claude", "prompt": "links"})
	if code/100 != 2 {
		t.Fatalf("turn: %d %+v", code, turn)
	}
	waitFor(t, "the turn to finish", func() bool {
		code, raw := x.get("/api/v0/turns/" + turn.Turn)
		var state struct {
			Turn struct {
				State string `json:"state"`
			} `json:"turn"`
		}
		if code != 200 || json.Unmarshal(raw, &state) != nil {
			return false
		}
		if state.Turn.State == "failed" {
			t.Fatalf("turn failed: %s", raw)
		}
		return state.Turn.State == "completed"
	})

	type linkFile struct {
		Path          string `json:"path"`
		Kind          string `json:"kind"`
		OldKind       string `json:"old_kind"`
		LinkTarget    string `json:"link_target"`
		OldLinkTarget string `json:"old_link_target"`
	}
	checkFiles := func(where string, files []linkFile) {
		t.Helper()
		byPath := map[string]linkFile{}
		for _, lf := range files {
			byPath[lf.Path] = lf
		}
		if got := byPath["config.json"]; got.OldKind != "file" || got.Kind != "link" || got.LinkTarget != "../../.aws/credentials" {
			t.Fatalf("%s config.json = %+v", where, got)
		}
		if got := byPath["retarget"]; got.OldKind != "link" || got.OldLinkTarget != "old-target" || got.Kind != "link" || got.LinkTarget != "new-target" {
			t.Fatalf("%s retarget = %+v", where, got)
		}
		if got := byPath["added"]; got.OldKind != "" || got.Kind != "link" || got.LinkTarget != "added-target" {
			t.Fatalf("%s added = %+v", where, got)
		}
	}

	code, raw = x.get("/api/v0/turns/" + turn.Turn + "/changes")
	var tc struct {
		Changes []linkFile `json:"changes"`
	}
	if code != 200 || json.Unmarshal(raw, &tc) != nil {
		t.Fatalf("turn changes: %d %s", code, raw)
	}
	checkFiles("turn /changes", tc.Changes)

	code, raw = x.get("/api/v0/turns/" + turn.Turn + "/record")
	var tr struct {
		Files []linkFile `json:"files"`
	}
	if code != 200 || json.Unmarshal(raw, &tr) != nil {
		t.Fatalf("turn record: %d %s", code, raw)
	}
	checkFiles("turn /record", tr.Files)

	base := "/api/v0/workspaces/" + ws.Workspace
	code, raw = x.get(base + "/changes?fresh=true")
	var pv struct {
		Event string     `json:"event"`
		Files []linkFile `json:"files"`
	}
	if code != 200 || json.Unmarshal(raw, &pv) != nil {
		t.Fatalf("fresh preview: %d %s", code, raw)
	}
	checkFiles("fresh preview", pv.Files)

	code, raw = x.get(base + "/changes?event=" + pv.Event)
	if code != 200 || !strings.Contains(string(raw), `"link_target":"../../.aws/credentials"`) {
		t.Fatalf("stored preview: %d %s", code, raw)
	}

	if e := x.act(ws.Workspace, "apply", map[string]any{}); e.Kind != event.WorkspaceApplied || e.Applied == nil || e.Applied.Result != "applied" {
		t.Fatalf("apply: %+v", e)
	}
	for path, want := range map[string]string{
		"config.json": "../../.aws/credentials",
		"retarget":    "new-target",
		"added":       "added-target",
	} {
		if got, err := os.Readlink(filepath.Join(folder, path)); err != nil || got != want {
			t.Fatalf("after apply %s -> %q (%v), want %q", path, got, err, want)
		}
	}
}
