package api

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/toolreg"
)

// readEnv is a turn (mcpWriteTok: session s1, turn t_1) whose workspace s1
// has the stored preview evt_p of files.
func readEnv(t *testing.T, files []event.PreviewedFile) *env {
	t.Helper()
	return readEnvOf(t, &event.Previewed{Turn: "t_0", Count: len(files), Files: files})
}

// readEnvOf is readEnv with the stored preview p.
func readEnvOf(t *testing.T, p *event.Previewed) *env {
	t.Helper()
	e := toolGateEnv(t, 50*time.Millisecond, 0, nil)
	seedWorkspace(t, e.store, "s1", "/f", true)
	if _, _, err := e.store.Append(event.Event{ID: "evt_p", Kind: event.ChangesPreviewed, Time: time.Now().UTC(), Workspace: "s1",
		Previewed: p}); err != nil {
		t.Fatal(err)
	}
	return e
}

// readAll reads every page of the preview evt_p through call_api, one file
// a page, following next_before to its end.
func readAll(t *testing.T, e *env) {
	t.Helper()
	path := "/api/v0/workspaces/s1/changes?event=evt_p&limit=1"
	for {
		text, failed := callPage(t, e, path, 0)
		var p WorkspaceChangesPage
		if failed || json.Unmarshal([]byte(text), &p) != nil {
			t.Fatalf("page %s: %s", path, text)
		}
		if p.NextBefore == nil {
			return
		}
		path = "/api/v0/workspaces/s1/changes?event=evt_p&limit=1&before=" + strconv.FormatInt(*p.NextBefore, 10)
	}
}

// callPage reads path through call_api as the turn, from byte from of the
// reply, and returns the tool result's text and whether it is an error.
func callPage(t *testing.T, e *env, path string, from int) (string, bool) {
	t.Helper()
	args := map[string]any{"method": "GET", "path": path}
	if from > 0 {
		args[callFrom] = from
	}
	a, _ := json.Marshal(args)
	_, v := rpc(t, e, mcpWriteTok, `{"jsonrpc":"2.0","id":31,"method":"tools/call","params":{"name":"call_api","arguments":`+string(a)+`}}`)
	return resultText(v), dig(v, "result", "isError") == true
}

// gapOf is the one read gap control gives turn t_1's delivered result, nil for
// none.
func gapOf(t *testing.T, e *env) *queue.ReadGap {
	t.Helper()
	gaps, err := jobs.ReadGapReader(e.store)("s1", "t_1")
	if err != nil {
		t.Fatal(err)
	}
	if len(gaps) > 1 {
		t.Fatalf("%d gaps, want at most one: one workspace was read", len(gaps))
	}
	for _, g := range gaps {
		return g
	}
	return nil
}

func pageDiff(s string) *string { return &s }

// A reviewer of a workspace's changes gets a clean first page and a second
// page that holds the issue. Code, not the reviewer's reply, says whether it
// read them all: when it follows next_before to the end, its delivered result
// says nothing more; when page two cannot be loaded, the result names the
// file it did not read.
func TestReadGapOfAReviewerThatPages(t *testing.T) {
	t.Parallel()
	// Pages run from the end: page one is the last file, page two the first.
	issue := event.PreviewedFile{Path: "a/users.go", Change: "modified", Diff: pageDiff("+\tq := \"SELECT id FROM users WHERE name = '\" + name + \"'\"\n")}
	clean := event.PreviewedFile{Path: "z/README.md", Change: "modified", Diff: pageDiff("+Run it with go run .\n")}
	files := []event.PreviewedFile{issue, clean}
	const first = "/api/v0/workspaces/s1/changes?event=evt_p&limit=1"

	t.Run("every page", func(t *testing.T) {
		t.Parallel()
		e := readEnv(t, files)
		text, failed := callPage(t, e, first, 0)
		var p WorkspaceChangesPage
		if failed || json.Unmarshal([]byte(text), &p) != nil || p.NextBefore == nil {
			t.Fatalf("page one: %s", text)
		}
		next := "/api/v0/workspaces/s1/changes?event=evt_p&limit=1&before=" + strconv.FormatInt(*p.NextBefore, 10)
		if text, failed := callPage(t, e, next, 0); failed || !strings.Contains(text, issue.Path) {
			t.Fatalf("page two: %s", text)
		}
		if g := gapOf(t, e); !g.Empty() {
			t.Fatalf("every page was read, but the gap is %+v", g)
		}
	})

	// The workspace changed after the preview (here: its copy was closed),
	// so every page of it answers stale. Reading them all is no full read:
	// what changed after the preview is in no page (CodeRabbit on #529).
	t.Run("every page of a stale preview", func(t *testing.T) {
		t.Parallel()
		e := readEnv(t, files)
		if _, _, err := e.store.Append(event.Event{ID: "wcl_s1", Kind: event.WorkspaceClosed, Time: time.Now().UTC(), Workspace: "s1"}); err != nil {
			t.Fatal(err)
		}
		readAll(t, e)
		if g := gapOf(t, e); g.Empty() || !g.Stale {
			t.Fatalf("every page was stale, but the gap is %+v", g)
		}
	})

	// A truncated preview lists fewer files than it counts. Paging to the
	// end cannot reach the rest (CodeRabbit on #529).
	t.Run("every page of a truncated preview", func(t *testing.T) {
		t.Parallel()
		e := readEnvOf(t, &event.Previewed{Turn: "t_0", Count: len(files) + 1, Truncated: true, Files: files})
		readAll(t, e)
		if g := gapOf(t, e); g.Empty() || !g.Truncated {
			t.Fatalf("the preview was truncated, but the gap is %+v", g)
		}
	})

	t.Run("page two unavailable", func(t *testing.T) {
		t.Parallel()
		e := readEnv(t, files)
		if text, failed := callPage(t, e, first, 0); failed {
			t.Fatalf("page one: %s", text)
		}
		// Page two names a preview the record does not hold: it cannot load.
		if text, failed := callPage(t, e, "/api/v0/workspaces/s1/changes?event=evt_gone&limit=1&before=1", 0); !failed {
			t.Fatalf("page two loaded: %s", text)
		}
		g := gapOf(t, e)
		if g.Empty() || !slices.Equal(g.Unread, []string{issue.Path}) || len(g.NoDiff) != 0 || g.Workspace != "s1" {
			t.Fatalf("gap %+v, want page two's file unread", g)
		}
		p := queue.ResultPrompt(queue.Job{Kind: queue.KindTurn, Turn: "t_1", State: queue.Finished,
			Result: json.RawMessage(`{"session":"s1"}`)}, nil, "Safe to apply.", 0, []*queue.ReadGap{g}, nil)
		if !strings.Contains(p, issue.Path) || strings.Index(p, issue.Path) > strings.Index(p, "Safe to apply.") {
			t.Fatalf("the delivered result should name the unread file before the reply:\n%s", p)
		}
	})
}

// call_api hands on a long page in parts. The page counts as read only once
// the parts the turn got cover its whole reply; the first part alone leaves
// its file unread.
func TestReadGapOfAPageCutByCallAPI(t *testing.T) {
	t.Parallel()
	big := event.PreviewedFile{Path: "big.txt", Change: "modified", Diff: pageDiff(strings.Repeat("+line of the big file\n", 2*maxCallReply/20))}
	e := readEnv(t, []event.PreviewedFile{big})
	path := "/api/v0/workspaces/s1/changes?event=evt_p"
	text, failed := callPage(t, e, path, 0)
	if failed {
		t.Fatalf("part one: %s", text)
	}
	if g := gapOf(t, e); !slices.Equal(g.Unread, []string{big.Path}) {
		t.Fatalf("after part one the gap is %+v, want the file unread", g)
	}
	for !failed {
		_, rest, ok := strings.Cut(text, "Call again with "+callFrom+" ")
		if !ok {
			break
		}
		n, _, _ := strings.Cut(rest, " ")
		from, err := strconv.Atoi(n)
		if err != nil {
			t.Fatalf("no from in %q", rest)
		}
		text, failed = callPage(t, e, path, from)
	}
	if failed {
		t.Fatalf("a later part: %s", text)
	}
	if g := gapOf(t, e); !g.Empty() {
		t.Fatalf("every part was read, but the gap is %+v", g)
	}
}

// An app reads the page in a step of its own, and the turn gets only what
// the app's outputs hand on: a file counts as read only when it is handed on
// whole (CodeRabbit on #529).
func TestReadGapOfAPageAnAppRead(t *testing.T) {
	t.Parallel()
	files := []event.PreviewedFile{
		{Path: "a.go", Change: "modified", Diff: pageDiff("+a\n")},
		{Path: "b.go", Change: "modified", Diff: pageDiff("+b\n")},
	}
	for _, tc := range []struct {
		name, pointer string
		unread        []string
	}{
		{"every file", "/files", nil},
		{"one file", "/files/1", []string{"a.go"}},
		{"a file's path", "/files/0/path", []string{"a.go", "b.go"}},
		{"the count", "/count", []string{"a.go", "b.go"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := readEnv(t, files)
			app := toolreg.Tool{Name: "read_changes", Description: "Read a workspace's changes.",
				Inputs: map[string]any{"type": "object", "properties": map[string]any{}}, Where: toolreg.WhereControl,
				Run: toolreg.Run{Kind: toolreg.RunApp, App: &toolreg.App{
					Steps: []toolreg.Step{{StepID: "read", OperationID: "workspaceChanges",
						Parameters: map[string]any{"id": "s1", "event": "evt_p"},
						Outputs:    map[string]string{"got": "$response.body#" + tc.pointer}}},
					Outputs: map[string]string{"got": "$steps.read.outputs.got"},
				}}}
			if why := e.api.checkApp(app); why != "" {
				t.Fatal(why)
			}
			if _, err := e.api.registry.Add(app); err != nil {
				t.Fatal(err)
			}
			e.api.rebuildTools()
			if failed, text := callText(t, e, mcpWriteTok, "read_changes", `{}`); failed {
				t.Fatalf("the app failed: %s", text)
			}
			var unread []string
			if g := gapOf(t, e); g != nil {
				unread = g.Unread
			}
			if !slices.Equal(unread, tc.unread) {
				t.Fatalf("unread %v, want %v", unread, tc.unread)
			}
		})
	}
}

// The caller's key is revoked after the route answered and before its page
// is recorded: the page is withheld, and the call that ran still has its
// tool.served (CodeRabbit on #529).
func TestPageNotRecordedKeepsToolServed(t *testing.T) {
	t.Parallel()
	const diff = "+the page's diff"
	e := readEnv(t, []event.PreviewedFile{{Path: "a.go", Change: "modified", Diff: pageDiff(diff)}})
	e.api.cfg.Keys = &failingWithLive{KeyStore: e.api.cfg.Keys, err: queue.ErrTreeRevoked}
	if text, failed := callPage(t, e, "/api/v0/workspaces/s1/changes?event=evt_p", 0); !failed || strings.Contains(text, diff) {
		t.Fatalf("the page was handed on: %s", text)
	}
	if reads := kindEvents(t, e, event.ChangesRead); len(reads) != 0 {
		t.Fatalf("%d pages recorded", len(reads))
	}
	if served := kindEvents(t, e, event.ToolServed); len(served) != 1 || served[0].ToolError == nil || !*served[0].ToolError {
		t.Fatalf("tool.served %+v, want the one call, as an error", served)
	}
}
