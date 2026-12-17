package queue

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/ids"
)

func TestFileJobEphemeralMemoryAndDrop(t *testing.T) {
	t.Parallel()
	q, _ := open(t)
	connB := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Connector: conB})
	connA := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Connector: conA})

	payload := []byte("\x89PNG\r\n\x1a\nfake-png-bytes")
	job, err := q.AskFileBy(DefaultTeam, conA, ids.WorkspaceID("ws_1111111111111111"), "ses_1", "f_01020304-shot.png", "image/png", payload, nil)
	if err != nil {
		t.Fatal(err)
	}
	if job.Kind != KindFile || job.Spec.FileSession != "ses_1" || job.Spec.FileName != "f_01020304-shot.png" {
		t.Fatalf("unexpected job: %+v", job)
	}
	gotBytes, gotMT, ok := q.PendingFile(job.ID)
	if !ok || !bytes.Equal(gotBytes, payload) || gotMT != "image/png" {
		t.Fatalf("PendingFile: ok=%v mt=%q len=%d", ok, gotMT, len(gotBytes))
	}
	// Another machine and turn places must not take conA's file job.
	if got := takesFolder(t, q, connB); got != "" {
		t.Fatalf("another machine took file job: %s", got)
	}
	if got := takes(t, q, connA); got != "" {
		t.Fatalf("turn lane took file job: %s", got)
	}
	if got := takesFolder(t, q, connA); got != job.ID {
		t.Fatalf("conA took %q, want %s", got, job.ID)
	}
	att := mustAttempt(t, q, job.ID)
	if _, _, err := q.Start(connA.ID, att, 1, lease); err != nil {
		t.Fatal(err)
	}
	hostPath := "/secret/runner/workdir/.files/ws_1111111111111111/ses_1/f_01020304-shot.png"
	resBytes, _ := json.Marshal(Result{File: &SessionFile{
		Path: hostPath, Name: "f_01020304-shot.png", Size: int64(len(payload)), MediaType: "image/png",
	}})
	if _, err := q.End(connA.ID, att, 1, Finish{Status: Finished, Result: resBytes}); err != nil {
		t.Fatal(err)
	}
	ended, err := q.Get(DefaultTeam, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Host path must NEVER be persisted in the stored job or attempt result.
	if strings.Contains(string(ended.Result), hostPath) {
		t.Fatalf("host path leaked into stored job result: %s", ended.Result)
	}
	for _, a := range ended.Attempts {
		if strings.Contains(string(a.Result), hostPath) {
			t.Fatalf("host path leaked into stored attempt result: %s", a.Result)
		}
	}
	shown, ok := q.FileShown(job.ID)
	if !ok || shown.Path != hostPath || shown.Size != int64(len(payload)) {
		t.Fatalf("FileShown: ok=%v got=%+v", ok, shown)
	}
	if err := q.DropFile(DefaultTeam, job.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := q.PendingFile(job.ID); ok {
		t.Fatal("PendingFile still held after DropFile")
	}
	if _, ok := q.FileShown(job.ID); ok {
		t.Fatal("FileShown still held after DropFile")
	}
	if js, err := q.List(DefaultTeam, Filter{Kind: KindFile}, 10); err != nil || len(js) != 0 {
		t.Fatalf("file jobs left in DB after DropFile: %d %v", len(js), err)
	}
}

func TestFileJobMemoryCapAndExpiry(t *testing.T) {
	t.Parallel()
	q, clk := open(t)

	chunk := make([]byte, MaxSessionFileBytes)
	var idsList []string
	// 6 x 10 MiB = 60 MiB <= 64 MiB succeeds; 7th fails with ErrTooManyFileBytes.
	for i := 0; i < 6; i++ {
		j, err := q.AskFileBy(DefaultTeam, conA, ids.WorkspaceID("ws_1"), "ses_1", "f.png", "image/png", chunk, nil)
		if err != nil {
			t.Fatalf("upload %d failed: %v", i, err)
		}
		idsList = append(idsList, j.ID)
	}
	if _, err := q.AskFileBy(DefaultTeam, conA, ids.WorkspaceID("ws_1"), "ses_1", "f.png", "image/png", chunk, nil); !errors.Is(err, ErrTooManyFileBytes) {
		t.Fatalf("7th upload err = %v, want ErrTooManyFileBytes", err)
	}
	// Advance past FolderWait: Sweep expires the queued jobs and frees RAM.
	clk.add(FolderWait + time.Second)
	if _, err := q.Sweep(); err != nil {
		t.Fatal(err)
	}
	for _, id := range idsList {
		if _, _, ok := q.PendingFile(id); ok {
			t.Fatalf("expired upload %s still in memory", id)
		}
	}
	// After expiry, a new upload succeeds immediately.
	j, err := q.AskFileBy(DefaultTeam, conA, ids.WorkspaceID("ws_1"), "ses_1", "f.png", "image/png", []byte("ok"), nil)
	if err != nil {
		t.Fatalf("upload after expiry failed: %v", err)
	}
	_ = q.DropFile(DefaultTeam, j.ID)
}
