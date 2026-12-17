package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/testwait"
)

// Minimal valid image headers recognized by http.DetectContentType.
var (
	samplePNG  = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x02\x00\x00\x00\x90wS\xde")
	sampleJPEG = []byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00\x01\x01\x00\x00\x01\x00\x01\x00\x00\xff\xd9")
	sampleGIF  = []byte("GIF89a\x01\x00\x01\x00\x00\x00\x00;")
	sampleWebP = []byte("RIFF\x1a\x00\x00\x00WEBPVP8 \x0e\x00\x00\x00\x00\x00\x00\x00")
)

func TestUploadSessionFileValidationAndAuth(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	ref, machine := e.folderRef(t, t.TempDir())
	ws := e.makeWorkspace(t, ref, machine, true)
	sess := e.makeSession(t, ws)

	upload := func(targetSess, query, ct string, body []byte) (int, string) {
		t.Helper()
		url := "/api/v0/sessions/" + targetSess + "/files"
		if query != "" {
			url += "?" + query
		}
		req := e.req(t, "POST", url, bytes.NewReader(body))
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		resp, raw := do(t, req)
		return resp.StatusCode, raw
	}

	// Unknown session -> 404.
	if code, _ := upload("ses_missing", "", "image/png", samplePNG); code != http.StatusNotFound {
		t.Fatalf("unknown session: %d, want 404", code)
	}
	// Empty body -> 400.
	if code, _ := upload(sess, "", "image/png", nil); code != http.StatusBadRequest {
		t.Fatalf("empty body: %d, want 400", code)
	}
	// Unsupported Content-Type -> 400.
	if code, _ := upload(sess, "", "text/plain", samplePNG); code != http.StatusBadRequest {
		t.Fatalf("text/plain Content-Type: %d, want 400", code)
	}
	// Non-image content -> 400.
	if code, _ := upload(sess, "", "application/octet-stream", []byte("not an image at all")); code != http.StatusBadRequest {
		t.Fatalf("non-image content: %d, want 400", code)
	}
	// Content-Type mismatch -> 400.
	if code, _ := upload(sess, "", "image/jpeg", samplePNG); code != http.StatusBadRequest {
		t.Fatalf("Content-Type mismatch: %d, want 400", code)
	}
	// Duplicate name query -> 400.
	if code, _ := upload(sess, "name=a.png&name=b.png", "image/png", samplePNG); code != http.StatusBadRequest {
		t.Fatalf("duplicate name query: %d, want 400", code)
	}
	// Too large (> 10 MiB) -> 413.
	big := make([]byte, queue.MaxSessionFileBytes+1)
	copy(big, samplePNG)
	if code, _ := upload(sess, "", "image/png", big); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized image: %d, want 413", code)
	}

	// Turn token authority: another Copy workspace's turn token gets 403.
	otherWS := e.makeWorkspace(t, ref, machine, true)
	otherSess := e.makeSession(t, otherWS)
	grants := map[string]run.Grant{
		"tok_other": {Session: otherSess, Turn: "t_other", Root: otherSess, Policy: policy.Of(policy.Copy)},
	}
	e.api.cfg.RunnerTokens = fakeTurns(e.store, grants)
	req := e.req(t, "POST", "/api/v0/sessions/"+sess+"/files", bytes.NewReader(samplePNG))
	req.Header.Set("Authorization", "Bearer tok_other")
	req.Header.Set("Content-Type", "image/png")
	if resp, _ := do(t, req); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign Copy turn token: %d, want 403", resp.StatusCode)
	}

	// Pre-read memory reservation: when MaxPendingFileBytes is full, the
	// handler answers 429 before reading the upload body.
	fullSlot, err := e.q.ReserveFile(queue.MaxPendingFileBytes)
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := upload(sess, "", "image/png", samplePNG); code != http.StatusTooManyRequests {
		fullSlot.Release()
		t.Fatalf("pool full: %d, want 429", code)
	}
	fullSlot.Release()

	// Direct workspace -> 409 (only Copy and Sandbox workspaces have a session files folder).
	directWS := e.makeWorkspace(t, ref, machine, false)
	directSess := e.makeSession(t, directWS)
	if code, raw := upload(directSess, "", "image/png", samplePNG); code != http.StatusConflict || !strings.Contains(raw, "Direct") && !strings.Contains(raw, "directly") {
		t.Fatalf("direct workspace: %d %s, want 409", code, raw)
	}

	// A put-away or closed Copy workspace still accepts uploads so a user
	// returning after idle put-away can attach an image before the next turn
	// rebuilds the copy.
	if _, _, err := e.store.Append(event.Event{
		ID: "evt_close_file_test", Kind: event.WorkspaceClosed, Workspace: ws, Time: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		var j queue.Job
		var att queue.Attempt
		found := false
		testwait.Until(t, "put-away file job queued or stopped", func() bool {
			select {
			case <-stop:
				return true
			default:
			}
			gotJ, gotAtt, ok, _, err := e.q.Take(e.reporter, time.Minute, queue.LaneFolders)
			if err != nil || !ok {
				return false
			}
			j, att, found = gotJ, gotAtt, true
			return true
		})
		if !found || j.Kind != queue.KindFile {
			return
		}
		if _, _, err := e.q.Start(e.reporter, att.ID, att.Number, time.Minute); err != nil {
			return
		}
		res, _ := json.Marshal(queue.Result{File: &queue.SessionFile{
			Path:      filepath.Join("/runner/workdir/.files", string(j.Spec.FileWorkspace), j.Spec.FileSession, j.Spec.FileName),
			Name:      j.Spec.FileName,
			Size:      int64(len(samplePNG)),
			MediaType: j.Spec.FileMediaType,
		}})
		_, _ = e.q.End(e.reporter, att.ID, att.Number, queue.Finish{Status: queue.Finished, Result: res})
	}()
	code, raw := upload(sess, "name=after-putaway.png", "image/png", samplePNG)
	close(stop)
	<-done
	if code != http.StatusCreated {
		t.Fatalf("put-away workspace upload: %d %s, want 201", code, raw)
	}

	// While a close job is actively queued for the workspace, uploads are refused (409).
	if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindClose, "", queue.Spec{Workspace: ids.WorkspaceID(ws), Machine: machine}, queue.Links{}); err != nil {
		t.Fatal(err)
	}
	if code, _ := upload(sess, "", "image/png", samplePNG); code != http.StatusConflict {
		t.Fatalf("closing workspace: %d, want 409", code)
	}
}

func TestUploadSessionFileAllImageTypesAndCleanup(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	ref, machine := e.folderRef(t, t.TempDir())
	ws := e.makeWorkspace(t, ref, machine, true)
	sess := e.makeSession(t, ws)

	cases := []struct {
		name, rawName, ct, wantMT, wantExt string
		data                               []byte
	}{
		{"png", "../../evil/screen shot.jpg", "image/png", "image/png", ".png", samplePNG},
		{"jpeg", "photo.jpeg", "image/jpeg", "image/jpeg", ".jpeg", sampleJPEG},
		{"gif", "", "image/gif", "image/gif", ".gif", sampleGIF},
		{"webp", "clip.webp", "application/octet-stream", "image/webp", ".webp", sampleWebP},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stop := make(chan struct{})
			done := make(chan struct{})
			go func() {
				defer close(done)
				var j queue.Job
				var att queue.Attempt
				found := false
				testwait.Until(t, "file job queued or stopped", func() bool {
					select {
					case <-stop:
						return true
					default:
					}
					gotJ, gotAtt, ok, _, err := e.q.Take(e.reporter, time.Minute, queue.LaneFolders)
					if err != nil || !ok {
						return false
					}
					j, att, found = gotJ, gotAtt, true
					return true
				})
				if !found || j.Kind != queue.KindFile {
					return
				}
				if _, _, err := e.q.Start(e.reporter, att.ID, att.Number, time.Minute); err != nil {
					return
				}
				gotBytes, _, held := e.q.PendingFile(j.Spec.FileKey)
				if !held || !bytes.Equal(gotBytes, tc.data) {
					_, _ = e.q.End(e.reporter, att.ID, att.Number, queue.Finish{
						Status: queue.Failed, Reason: queue.ReasonSetup,
						Result: json.RawMessage(`{"refused":"bytes mismatch","status":500}`),
					})
					return
				}
				res, _ := json.Marshal(queue.Result{File: &queue.SessionFile{
					Path:      filepath.Join("/runner/workdir/.files", string(j.Spec.FileWorkspace), j.Spec.FileSession, j.Spec.FileName),
					Name:      j.Spec.FileName,
					Size:      int64(len(gotBytes)),
					MediaType: j.Spec.FileMediaType,
				}})
				_, _ = e.q.End(e.reporter, att.ID, att.Number, queue.Finish{Status: queue.Finished, Result: res})
			}()

			u := "/api/v0/sessions/" + sess + "/files"
			if tc.rawName != "" {
				u += "?name=" + url.QueryEscape(tc.rawName)
			}
			req := e.req(t, "POST", u, bytes.NewReader(tc.data))
			req.Header.Set("Content-Type", tc.ct)
			resp, raw := do(t, req)
			close(stop)
			<-done
			if resp.StatusCode != http.StatusCreated {
				t.Fatalf("upload %s: %d %s", tc.name, resp.StatusCode, raw)
			}
			var got queue.SessionFile
			if err := json.Unmarshal([]byte(raw), &got); err != nil {
				t.Fatal(err)
			}
			if got.MediaType != tc.wantMT || got.Size != int64(len(tc.data)) || !strings.HasSuffix(got.Name, tc.wantExt) {
				t.Fatalf("unexpected SessionFile: %+v", got)
			}
			if strings.Contains(got.Name, "..") || strings.Contains(got.Name, "/") {
				t.Fatalf("unsanitized file name: %q", got.Name)
			}
			if !strings.HasSuffix(got.Path, "/"+string(ids.WorkspaceID(ws))+"/"+sess+"/"+got.Name) {
				t.Fatalf("unexpected path: %q", got.Path)
			}
			// Ephemeral job must be removed once read.
			if js, err := e.q.List(queue.DefaultTeam, queue.Filter{Kind: queue.KindFile}, 10); err != nil || len(js) != 0 {
				t.Fatalf("file jobs left after upload: %d %v", len(js), err)
			}
		})
	}
}
