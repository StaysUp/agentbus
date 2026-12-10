//go:build integration

package main

import (
	"io"
	"net/http"
	"path/filepath"
	"reflect"
	"strconv"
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

	preview := func(query string) (api.WorkspaceChangesPage, bool) {
		t.Helper()
		var p struct {
			api.WorkspaceChangesPage
			DiscardIfMatch bool `json:"discard_if_match"`
		}
		if code, out := c.call("GET", path+"/changes"+query, nil, &p); code != http.StatusOK || p.Event == "" {
			t.Fatalf("preview: %d %s", code, out)
		}
		return p.WorkspaceChangesPage, p.DiscardIfMatch
	}
	discard := func(match string) (int, []byte) {
		t.Helper()
		req, err := http.NewRequest("POST", c.base+path+"/discard", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		if match != "" {
			req.Header.Set("If-Match", match)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, out
	}
	before, supported := preview("")
	second := c.turn(map[string]any{"session": first.Session, "agent": "claude", "prompt": "p2"})
	third := c.turn(map[string]any{"session": first.Session, "agent": "claude", "prompt": "p3"})
	if pinned, _ := preview("?event=" + before.Event); !pinned.Stale {
		t.Fatalf("old preview was not marked stale: %+v", pinned)
	}
	if code, out := discard(strconv.Quote(before.Event)); code != http.StatusPreconditionFailed || !strings.Contains(string(out), "Refresh Changes") {
		t.Fatalf("discard using the old preview: %d %s, want 412 and refresh guidance", code, out)
	}
	after, stillSupported := preview("?fresh=true")
	wantTurns := []string{first.Turn, second.Turn, third.Turn}
	if !supported || !stillSupported || after.Count != before.Count || !reflect.DeepEqual(after.Turns, wantTurns) {
		t.Fatalf("fresh preview must carry the guard and every intact turn and the same file count: %+v", after)
	}
	if code, _ := discard(before.Event); code != http.StatusBadRequest {
		t.Fatalf("unquoted preview returned %d, want 400", code)
	}
	code, out := discard(strconv.Quote(after.Event))
	if code != http.StatusAccepted {
		t.Fatalf("discard using the fresh preview: %d %s", code, out)
	}
	if e := awaitAction(t, c.get, workspace, code, out); e.Discarded == nil || !reflect.DeepEqual(e.Discarded.DroppedTurns, wantTurns) {
		t.Fatalf("fresh confirmation did not drop precisely the previewed turns: %+v", e.Discarded)
	}
	if code, out := discard(strconv.Quote(after.Event)); code != http.StatusPreconditionFailed {
		t.Fatalf("replayed preview: %d %s, want 412", code, out)
	}
	if got := fileText(t, filepath.Join(folder, "a.txt")); got != "one\n" {
		t.Fatalf("discard wrote into the person's folder: %q", got)
	}

	fourth := c.turn(map[string]any{"session": first.Session, "agent": "claude", "prompt": "p1"})
	current, _ := preview("?fresh=true")
	code, out = discard(strconv.Quote(current.Event))
	if e := awaitAction(t, c.get, workspace, code, out); e.Discarded == nil || !reflect.DeepEqual(e.Discarded.DroppedTurns, []string{fourth.Turn}) {
		t.Fatalf("a current preview after workspace reuse did not discard the fourth turn: %d %s", code, out)
	}

	fifth := c.turn(map[string]any{"session": first.Session, "agent": "claude", "prompt": "p1"})
	code, out = discard("")
	if e := awaitAction(t, c.get, workspace, code, out); e.Discarded == nil || !reflect.DeepEqual(e.Discarded.DroppedTurns, []string{fifth.Turn}) {
		t.Fatalf("legacy request did not discard the fifth turn: %+v", e.Discarded)
	}
}
