package api

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
)

// A preview over the metadata bound is reported plainly, not silently: the
// route reuses the stored changes.previewed event, serves count as the whole
// number of files while files holds only a page, says truncated, and pages
// the rest pinned to the same event.
func TestSessionChangesReportsTruncatedAndPagesPinned(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	now := time.Now().UTC()
	// A stored preview where more files exist than it kept (too many to send).
	files := make([]event.PreviewedFile, 0, 3)
	for i := 0; i < 3; i++ {
		files = append(files, event.PreviewedFile{Path: fmt.Sprintf("f%02d.txt", i), Change: "added"})
	}
	sb := true
	wc := event.Event{ID: "wc_ws1", Kind: event.WorkspaceCreated, Time: now, Workspace: "ws1",
		FolderRef: "fld_0123456789abcdef", Machine: "con_aaaaaaaaaaaaaaaa", Sandbox: &sb}
	if _, _, err := e.store.Append(wc); err != nil {
		t.Fatal(err)
	}
	ev := event.Event{ID: "evt_p", Kind: event.ChangesPreviewed, Time: now, Workspace: "ws1",
		Previewed: &event.Previewed{Turn: "t_1", Count: 5000, Truncated: true, Files: files}}
	if _, _, err := e.store.Append(ev); err != nil {
		t.Fatal(err)
	}

	// The route reuses the stored preview (no fresh) and reports it plainly.
	var p WorkspaceChangesPage
	if getJSON(t, e, "/api/v0/workspaces/ws1/changes?limit=2", &p) != http.StatusOK {
		t.Fatal("changes")
	}
	if p.Count != 5000 || !p.Truncated || len(p.Files) != 2 || p.Event != "evt_p" || p.PreviewedAt == nil || p.NextBefore == nil {
		t.Fatalf("first page: %+v", p)
	}
	if p.DiscardPreview || p.DiscardPreviewEvent != "" {
		t.Fatalf("a service without a queue cannot offer guarded discard: %+v", p)
	}
	// count minus the files a reader has seen is how many are left out: plain.
	seen := len(p.Files)

	// Page the rest, pinned to the same event so the snapshot is stable.
	var p2 WorkspaceChangesPage
	path := "/api/v0/workspaces/ws1/changes?limit=2&event=evt_p&before=" + strconv.FormatInt(*p.NextBefore, 10)
	if getJSON(t, e, path, &p2) != http.StatusOK {
		t.Fatal("second page")
	}
	if p2.Count != 5000 || !p2.Truncated || p2.Event != "evt_p" || p2.NextBefore != nil {
		t.Fatalf("second page: %+v", p2)
	}
	seen += len(p2.Files)
	if seen != 3 {
		t.Fatalf("paged %d of the %d kept files", seen, len(files))
	}
}

func TestDiscardPreviewRequiresRefreshForStoredPreviewWithoutWorkRevision(t *testing.T) {
	e := newJobsEnv(t)
	e.q.ReadAppliedWith(e.store.Applied)
	workspace := "ws_0123456789abcdef"
	seedWorkspace(t, e.store, workspace, t.TempDir(), true)
	preview := event.Event{ID: newEventID(), Kind: event.ChangesPreviewed, Time: time.Now().UTC(), Workspace: workspace,
		Previewed: &event.Previewed{Turn: "t_first", Count: 1}}
	if _, _, err := e.store.Append(preview); err != nil {
		t.Fatal(err)
	}
	path := "/api/v0/workspaces/" + workspace
	var page WorkspaceChangesPage
	if code := getJSON(t, e, path+"/changes?event="+preview.ID, &page); code != http.StatusOK ||
		!page.DiscardPreview || page.DiscardPreviewEvent != "" || page.Event != preview.ID || !page.Stale {
		t.Fatalf("older stored preview should keep its paging event but have no Discard confirmation: %d %+v", code, page)
	}
	body := strings.NewReader(fmt.Sprintf(`{"preview_event":%q}`, preview.ID))
	r := e.req(t, "POST", path+"/discard-preview", body)
	r.Header.Set("Content-Type", "application/json")
	if resp, raw := do(t, r); resp.StatusCode != http.StatusPreconditionFailed {
		t.Fatalf("discard using a preview from before the upgrade: %d %s, want 412", resp.StatusCode, raw)
	}
}

func TestDiscardPreviewRequiresAnEvent(t *testing.T) {
	e := newJobsEnv(t)
	workspace := "ws_0123456789abcdef"
	seedWorkspace(t, e.store, workspace, t.TempDir(), true)
	other := "ws_aaaaaaaaaaaaaaaa"
	seedWorkspace(t, e.store, other, t.TempDir(), true)
	workEnd := int64(0)
	otherPreview := event.Event{ID: newEventID(), Kind: event.ChangesPreviewed, Time: time.Now().UTC(), Workspace: other,
		Previewed: &event.Previewed{Turn: "t_first", Count: 1, WorkEnd: &workEnd}}
	if _, _, err := e.store.Append(otherPreview); err != nil {
		t.Fatal(err)
	}
	path := "/api/v0/workspaces/" + workspace + "/discard-preview"
	for _, tc := range []struct {
		name string
		body string
		want int
	}{
		{"no body", "", http.StatusBadRequest},
		{"missing", `{}`, http.StatusBadRequest},
		{"null", `{"preview_event":null}`, http.StatusBadRequest},
		{"malformed JSON", `{"preview_event":`, http.StatusBadRequest},
		{"unknown field", `{"preview_event":"evt_0123456789abcdef","other":true}`, http.StatusBadRequest},
		{"wrong id shape", `{"preview_event":"evt_0123456789abcdeg"}`, http.StatusBadRequest},
		{"quoted id", `{"preview_event":"\"evt_0123456789abcdef\""}`, http.StatusBadRequest},
		{"unknown preview", `{"preview_event":"evt_0123456789abcdef"}`, http.StatusPreconditionFailed},
		{"other workspace's preview", fmt.Sprintf(`{"preview_event":%q}`, otherPreview.ID), http.StatusPreconditionFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := e.req(t, "POST", path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			resp, raw := do(t, req)
			if resp.StatusCode != tc.want {
				t.Fatalf("discard preview: %d %s, want %d", resp.StatusCode, raw, tc.want)
			}
		})
	}
}

func TestLegacyDiscardIgnoresPreviewHeader(t *testing.T) {
	e := newJobsEnv(t)
	e.q.ReadAppliedWith(e.store.Applied)
	workspace := "ws_0123456789abcdef"
	seedWorkspace(t, e.store, workspace, t.TempDir(), true)
	r := e.req(t, "POST", "/api/v0/workspaces/"+workspace+"/discard", nil)
	r.Header.Set("If-Match", `"evt_0123456789abcdef"`)
	resp, raw := do(t, r)
	if resp.StatusCode != http.StatusOK || !strings.Contains(raw, `"already":true`) {
		t.Fatalf("legacy discard: %d %s, want 200 with already", resp.StatusCode, raw)
	}
}
