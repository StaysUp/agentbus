package jobs

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
)

func TestAttemptFileStreamsAndRefusesPostClose(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), func() time.Time { return now }, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Queue: q, TurnKeys: TurnKeysOf(mainTok), EnrollToken: enrollTok, MaxWait: 200 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(func() { srv.Close(); q.Close() })

	const machine = testConnector
	en := enroll(t, srv, 1)

	ws := ids.WorkspaceID("ws_file_http_0001")
	payload := []byte("\x89PNG\r\n\x1a\nfile-bytes")

	// Happy path: runner fetches uploaded bytes with octet-stream + nosniff.
	f1, err := q.AskFileBy(queue.DefaultTeam, machine, ws, "ses_1", "f_1.png", "image/png", payload, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = q.DropFile(queue.DefaultTeam, f1.ID, f1.Spec.FileKey) })
	gotJ, att1, ok, _, err := q.Take(en.Runner.ID, time.Minute, queue.LaneFolders)
	if err != nil || !ok || gotJ.ID != f1.ID {
		t.Fatalf("take f1: ok=%v err=%v job=%+v", ok, err, gotJ)
	}
	if _, _, err := q.Start(en.Runner.ID, att1.ID, att1.Number, time.Minute); err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v0/runner/attempts/"+att1.ID+"/file?number=1", nil)
	req.Header.Set("Authorization", "Bearer "+en.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, payload) || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("happy fetch: status=%d ct=%q nosniff=%q body=%q", resp.StatusCode, resp.Header.Get("Content-Type"), resp.Header.Get("X-Content-Type-Options"), body)
	}
	if _, err := q.End(en.Runner.ID, att1.ID, att1.Number, queue.Finish{Status: queue.Finished}); err != nil {
		t.Fatal(err)
	}

	// Post-close refusal: an upload created before a close finishes is refused
	// with 409 when its runner fetches the file after the close completes.
	now = now.Add(time.Second)
	f2, err := q.AskFileBy(queue.DefaultTeam, machine, ws, "ses_1", "f_2.png", "image/png", payload, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = q.DropFile(queue.DefaultTeam, f2.ID, f2.Spec.FileKey) })

	now = now.Add(time.Second)
	cl, _, err := q.Create(queue.DefaultTeam, queue.KindClose, "", queue.Spec{Workspace: ws, Machine: machine}, queue.Links{})
	if err != nil {
		t.Fatal(err)
	}
	gotCl, clAtt, ok, _, err := q.Take(en.Runner.ID, time.Minute, queue.LaneInteractive)
	if err != nil || !ok || gotCl.ID != cl.ID {
		t.Fatalf("take close: ok=%v err=%v job=%+v", ok, err, gotCl)
	}
	if _, _, err := q.Start(en.Runner.ID, clAtt.ID, clAtt.Number, time.Minute); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Second)
	if _, err := q.End(en.Runner.ID, clAtt.ID, clAtt.Number, queue.Finish{Status: queue.Finished}); err != nil {
		t.Fatal(err)
	}

	gotF2, att2, ok, _, err := q.Take(en.Runner.ID, time.Minute, queue.LaneFolders)
	if err != nil || !ok || gotF2.ID != f2.ID {
		t.Fatalf("take f2: ok=%v err=%v job=%+v", ok, err, gotF2)
	}
	if _, _, err := q.Start(en.Runner.ID, att2.ID, att2.Number, time.Minute); err != nil {
		t.Fatal(err)
	}
	req2, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v0/runner/attempts/"+att2.ID+"/file?number=1", nil)
	req2.Header.Set("Authorization", "Bearer "+en.Token)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusConflict {
		t.Fatalf("fetch after close finished: status=%d, want 409", resp2.StatusCode)
	}
}
