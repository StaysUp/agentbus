//go:build integration

package main

import (
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/staysup/agentbus/api"
)

func TestDiscardPreviewLeavesNewerWork(t *testing.T) {
	bin, bins := built(t), standInDir(t)
	home, addr := t.TempDir(), freeAddr(t)
	process := startProc(t, bin, home, bins, "up", "-listen", addr, "-replay=false")
	c := waitService(t, process, addr, home)
	folder := personFolder(t)
	first := c.turn(map[string]any{"folder": folder, "agent": "claude", "prompt": "p1"})
	workspace := c.ws[first.Session]
	path := "/api/v0/workspaces/" + workspace

	preview := func(query string) api.WorkspaceChangesPage {
		t.Helper()
		var page api.WorkspaceChangesPage
		if code, out := c.call("GET", path+"/changes"+query, nil, &page); code != http.StatusOK || page.Event == "" {
			t.Fatalf("preview: %d %s", code, out)
		}
		return page
	}
	discard := func(event string) (int, []byte) {
		code, out := c.call("POST", path+"/discard-preview", map[string]string{"preview_event": event}, nil)
		return code, []byte(out)
	}
	before := preview("")
	if !before.DiscardPreview || before.DiscardPreviewEvent != before.Event {
		t.Fatalf("current preview has no confirmation event: %+v", before)
	}
	second := c.turn(map[string]any{"session": first.Session, "agent": "claude", "prompt": "p2"})
	third := c.turn(map[string]any{"session": first.Session, "agent": "claude", "prompt": "p3"})
	if pinned := preview("?event=" + before.Event); !pinned.Stale || !pinned.DiscardPreview || pinned.DiscardPreviewEvent != "" {
		t.Fatalf("older preview should remain readable without a confirmation event: %+v", pinned)
	}
	if code, out := discard(before.DiscardPreviewEvent); code != http.StatusPreconditionFailed || !strings.Contains(string(out), "Refresh Changes") {
		t.Fatalf("discard using the old preview: %d %s, want 412 and refresh guidance", code, out)
	}
	after := preview("?fresh=true")
	wantTurns := []string{first.Turn, second.Turn, third.Turn}
	if !after.DiscardPreview || after.DiscardPreviewEvent != after.Event || after.Count != before.Count || !reflect.DeepEqual(after.Turns, wantTurns) {
		t.Fatalf("fresh preview must carry the guard and every intact turn and the same file count: %+v", after)
	}
	if code, out := c.call("POST", path+"/discard-preview", nil, nil); code != http.StatusBadRequest {
		t.Fatalf("discard without the preview body: %d %s, want 400", code, out)
	}
	code, out := discard(after.DiscardPreviewEvent)
	if code != http.StatusAccepted {
		t.Fatalf("discard using the fresh preview: %d %s", code, out)
	}
	if e := awaitAction(t, c.get, workspace, code, out); e.Discarded == nil || !reflect.DeepEqual(e.Discarded.DroppedTurns, wantTurns) {
		t.Fatalf("fresh confirmation did not drop precisely the previewed turns: %+v", e.Discarded)
	}
	if code, out := discard(after.DiscardPreviewEvent); code != http.StatusPreconditionFailed {
		t.Fatalf("replayed preview: %d %s, want 412", code, out)
	}
	if got := fileText(t, filepath.Join(folder, "a.txt")); got != "one\n" {
		t.Fatalf("discard wrote into the person's folder: %q", got)
	}

	fourth := c.turn(map[string]any{"session": first.Session, "agent": "claude", "prompt": "p1"})
	current := preview("?fresh=true")
	code, out = discard(current.DiscardPreviewEvent)
	if e := awaitAction(t, c.get, workspace, code, out); e.Discarded == nil || !reflect.DeepEqual(e.Discarded.DroppedTurns, []string{fourth.Turn}) {
		t.Fatalf("a current preview after workspace reuse did not discard the fourth turn: %d %s", code, out)
	}

	fifth := c.turn(map[string]any{"session": first.Session, "agent": "claude", "prompt": "p1"})
	legacyCode, legacyOut := c.call("POST", path+"/discard", nil, nil)
	if e := awaitAction(t, c.get, workspace, legacyCode, []byte(legacyOut)); e.Discarded == nil || !reflect.DeepEqual(e.Discarded.DroppedTurns, []string{fifth.Turn}) {
		t.Fatalf("legacy request did not discard the fifth turn: %+v", e.Discarded)
	}
}
