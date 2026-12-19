package queue

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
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
	gotBytes, gotMT, ok := q.PendingFile(job.Spec.FileKey)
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
	if err := q.DropFile(DefaultTeam, job.ID, job.Spec.FileKey); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := q.PendingFile(job.Spec.FileKey); ok {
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
	var keys []string
	// 6 x 10 MiB = 60 MiB <= 64 MiB succeeds; 7th fails with ErrTooManyFileBytes.
	for i := 0; i < 6; i++ {
		j, err := q.AskFileBy(DefaultTeam, conA, ids.WorkspaceID("ws_1"), "ses_1", "f.png", "image/png", chunk, nil)
		if err != nil {
			t.Fatalf("upload %d failed: %v", i, err)
		}
		keys = append(keys, j.Spec.FileKey)
	}
	if _, err := q.AskFileBy(DefaultTeam, conA, ids.WorkspaceID("ws_1"), "ses_1", "f.png", "image/png", chunk, nil); !errors.Is(err, ErrTooManyFileBytes) {
		t.Fatalf("7th upload err = %v, want ErrTooManyFileBytes", err)
	}
	// Advance past FolderWait: Sweep expires the queued jobs and frees RAM.
	clk.add(FolderWait + time.Second)
	if _, err := q.Sweep(); err != nil {
		t.Fatal(err)
	}
	for _, key := range keys {
		if _, _, ok := q.PendingFile(key); ok {
			t.Fatalf("expired upload %s still in memory", key)
		}
	}
	// After expiry, a new upload succeeds immediately.
	j, err := q.AskFileBy(DefaultTeam, conA, ids.WorkspaceID("ws_1"), "ses_1", "f.png", "image/png", []byte("ok"), nil)
	if err != nil {
		t.Fatalf("upload after expiry failed: %v", err)
	}
	_ = q.DropFile(DefaultTeam, j.ID, j.Spec.FileKey)
}

func TestFileSlotReservationAndRollback(t *testing.T) {
	t.Parallel()
	q, _ := open(t)
	// Reserve the entire 64 MiB pool before reading any body: another reservation fails.
	slot, err := q.ReserveFile(MaxPendingFileBytes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.ReserveFile(1); !errors.Is(err, ErrTooManyFileBytes) {
		t.Fatalf("expected ErrTooManyFileBytes when pool reserved, got %v", err)
	}
	// Commit a small 4-byte payload using that slot: the unused bytes return to the pool.
	j, err := q.AskFileWithSlot(slot, DefaultTeam, conA, ids.WorkspaceID("ws_slot"), "ses_1", "f.png", "image/png", []byte("tiny"), nil)
	if err != nil {
		t.Fatal(err)
	}
	slot.Release() // idempotent after commit
	slot2, err := q.ReserveFile(MaxPendingFileBytes - 4)
	if err != nil {
		t.Fatalf("unused reserved bytes were not released on commit: %v", err)
	}
	slot2.Release()
	if err := q.DropFile(DefaultTeam, j.ID, j.Spec.FileKey); err != nil {
		t.Fatal(err)
	}
	// A failed DB transaction rolls back the committed payload and frees its bytes.
	rn := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Connector: conA})
	if _, err := q.db.Exec(`INSERT INTO copies(id, team, runner, kind, folder, created, closed) VALUES('ws_closed', ?, ?, 'copy', 'ws_closed', 0, 1)`, DefaultTeam, rn.ID); err != nil {
		t.Fatal(err)
	}
	slot3, err := q.ReserveFile(MaxPendingFileBytes)
	if err != nil {
		t.Fatal(err)
	}
	defer slot3.Release()
	if _, err := q.AskFileWithSlot(slot3, DefaultTeam, conA, ids.WorkspaceID("ws_closed"), "ses_1", "f.png", "image/png", make([]byte, MaxSessionFileBytes), nil); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("expected ErrSessionClosed, got %v", err)
	}
	// Entire pool must be free again after rollback.
	slot4, err := q.ReserveFile(MaxPendingFileBytes)
	if err != nil {
		t.Fatalf("bytes leaked after failed AskFileWithSlot: %v", err)
	}
	slot4.Release()
}

func TestFileClosedSinceAndInFlightCloseRefusal(t *testing.T) {
	t.Parallel()
	q, clk := open(t)
	rn := capsRunner(t, q, nil, &Capabilities{Wall: testWall(), Connector: conA})
	ws := ids.WorkspaceID("ws_close_race_01")

	// Upload queued before any close starts.
	fJob, err := q.AskFileBy(DefaultTeam, conA, ws, "ses_1", "f_1.png", "image/png", []byte("png"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer q.DropFile(DefaultTeam, fJob.ID, fJob.Spec.FileKey)
	if closed, err := q.FileClosedSince(DefaultTeam, ws, fJob.Created); err != nil || closed {
		t.Fatalf("before close: closed=%v err=%v, want false", closed, err)
	}

	// Queue a close for the same workspace: FileClosedSince is true and a new
	// upload is refused while the close is in flight.
	clk.add(time.Second)
	cl, _, err := q.create(DefaultTeam, KindClose, "", Spec{Workspace: ws, Machine: conA}, Links{}, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if closed, err := q.FileClosedSince(DefaultTeam, ws, fJob.Created); err != nil || !closed {
		t.Fatalf("during queued close: closed=%v err=%v, want true", closed, err)
	}
	if _, err := q.AskFileBy(DefaultTeam, conA, ws, "ses_1", "f_2.png", "image/png", []byte("png"), nil); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("upload during queued close: err=%v, want ErrSessionClosed", err)
	}

	// Finish the close after fJob.Created: FileClosedSince stays true for fJob.
	if got := takes(t, q, rn); got != cl.ID {
		t.Fatalf("expected runner to take close %s, got %s", cl.ID, got)
	}
	att := mustAttempt(t, q, cl.ID)
	if _, _, err := q.Start(rn.ID, att, 1, lease); err != nil {
		t.Fatal(err)
	}
	clk.add(time.Second)
	if _, err := q.End(rn.ID, att, 1, Finish{Status: Finished}); err != nil {
		t.Fatal(err)
	}
	if closed, err := q.FileClosedSince(DefaultTeam, ws, fJob.Created); err != nil || !closed {
		t.Fatalf("after close finished >= fJob.Created: closed=%v err=%v, want true", closed, err)
	}

	// A new upload created strictly after the close finished is NOT blocked by
	// that earlier close.
	clk.add(time.Second)
	fJob2, err := q.AskFileBy(DefaultTeam, conA, ws, "ses_1", "f_3.png", "image/png", []byte("png"), nil)
	if err != nil {
		t.Fatalf("upload after close finished failed: %v", err)
	}
	defer q.DropFile(DefaultTeam, fJob2.ID, fJob2.Spec.FileKey)
	if closed, err := q.FileClosedSince(DefaultTeam, ws, fJob2.Created); err != nil || closed {
		t.Fatalf("for upload after earlier close: closed=%v err=%v, want false", closed, err)
	}

	// A future-scheduled queued put-away does NOT block new uploads or trigger FileClosedSince,
	// nor does a put-away finished with Kept (no copy removed).
	clk.add(time.Second)
	future := clk.now().Add(30 * time.Minute)
	pa, _, err := q.createAt(DefaultTeam, KindPutAway, "", Spec{Workspace: ws, Machine: conA}, Links{Because: &Because{On: "on_1", Event: "evt_1", Seq: 1}}, nil, "", nil, &future, nil)
	if err != nil {
		t.Fatal(err)
	}
	if closed, err := q.FileClosedSince(DefaultTeam, ws, fJob2.Created); err != nil || closed {
		t.Fatalf("during queued put-away: closed=%v err=%v, want false", closed, err)
	}
	fJob3, err := q.AskFileBy(DefaultTeam, conA, ws, "ses_1", "f_4.png", "image/png", []byte("png"), nil)
	if err != nil {
		t.Fatalf("upload during queued future put-away should succeed: %v", err)
	}
	defer q.DropFile(DefaultTeam, fJob3.ID, fJob3.Spec.FileKey)
	clk.add(time.Second)
	keptRes, _ := json.Marshal(Result{Kept: KeptUnapplied, OutcomeDue: true})
	if _, err := q.db.Exec(`UPDATE jobs SET state = ?, result = ?, updated = ?, ended = ? WHERE id = ?`,
		Finished, string(keptRes), nanos(clk.now()), nanos(clk.now()), pa.ID); err != nil {
		t.Fatal(err)
	}
	if closed, err := q.FileClosedSince(DefaultTeam, ws, fJob3.Created); err != nil || closed {
		t.Fatalf("after kept put-away: closed=%v err=%v, want false", closed, err)
	}

	// Once a put-away is actually taken/running, it DOES block uploads and trigger FileClosedSince.
	paRun, _, err := q.create(DefaultTeam, KindPutAway, "", Spec{Workspace: ws, Machine: conA}, Links{Because: &Because{On: "on_2", Event: "evt_2", Seq: 2}}, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := takes(t, q, rn); got != paRun.ID {
		t.Fatalf("expected runner to take put-away %s, got %s", paRun.ID, got)
	}
	if closed, err := q.FileClosedSince(DefaultTeam, ws, fJob3.Created); err != nil || !closed {
		t.Fatalf("during taken put-away: closed=%v err=%v, want true", closed, err)
	}
	if _, err := q.AskFileBy(DefaultTeam, conA, ws, "ses_1", "f_5.png", "image/png", []byte("png"), nil); !errors.Is(err, ErrSessionClosed) {
		t.Fatalf("upload during taken put-away: err=%v, want ErrSessionClosed", err)
	}
}

func completeFileUpload(t *testing.T, r *putAwayRig, name, status string) {
	t.Helper()
	fJob, err := r.q.AskFileBy(DefaultTeam, conA, r.ws, string(r.ws), name, "image/png", []byte("png"), nil)
	if err != nil {
		t.Fatalf("upload %s failed: %v", name, err)
	}
	if got := takesFolder(t, r.q, r.rn); got != fJob.ID {
		t.Fatalf("expected runner to take file job %s, got %s", fJob.ID, got)
	}
	att := mustAttempt(t, r.q, fJob.ID)
	if _, _, err := r.q.Start(r.rn.ID, att, 1, lease); err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.End(r.rn.ID, att, 1, Finish{Status: status}); err != nil {
		t.Fatal(err)
	}
	if err := r.q.DropFile(DefaultTeam, fJob.ID, fJob.Spec.FileKey); err != nil {
		t.Fatal(err)
	}
	if js, err := r.q.List(DefaultTeam, Filter{Kind: KindFile}, 10); err != nil || len(js) != 0 {
		t.Fatalf("file job not dropped: %d %v", len(js), err)
	}
}

func TestFileUploadKeepsWaitingPutAway(t *testing.T) {
	t.Parallel()
	r := newPutAwayRig(t, Result{})
	p := r.settle(t)
	r.c.add(quiet - time.Minute)

	// Upload a file during the idle window and finish/drop it as the API does.
	completeFileUpload(t, r, "f_01020304-shot.png", Finished)

	// Advance past not_before: decidePutAways sees copies.file_used_seq >=
	// because.Seq, ends the put-away as KeptUsed, and hands no close to the runner.
	r.c.add(2 * time.Minute)
	r.takeNone(t)
	kept(t, r.q, p.ID, KeptUsed)
}

func TestFileUploadBeforeFireRecordOnsKeepsPutAway(t *testing.T) {
	t.Parallel()
	r := newPutAwayRig(t, Result{})

	// 1. Record workspace.discarded before FireRecordOns has processed it.
	r.record(t)
	if _, _, err := r.st.Append(event.Event{
		ID:        NewID("evt_"),
		Kind:      event.WorkspaceDiscarded,
		Time:      r.c.now(),
		Workspace: string(r.ws),
		Discarded: &event.Discarded{ResetTo: "base"},
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Upload completes and is dropped while no put_away job exists yet.
	completeFileUpload(t, r, "f_01020304-early.png", Finished)

	// 3. FireRecordOns now creates the put-away for the earlier discard event.
	if _, err := r.fire(); err != nil {
		t.Fatal(err)
	}
	var paID string
	if err := r.q.db.QueryRow(`SELECT id FROM jobs WHERE kind = 'put_away' ORDER BY rowid DESC LIMIT 1`).Scan(&paID); err != nil {
		t.Fatalf("no put-away queued: %v", err)
	}

	// 4. Advance past not_before: put-away must keep the copy as KeptUsed.
	r.c.add(quiet)
	r.takeNone(t)
	kept(t, r.q, paID, KeptUsed)
}

func TestFailedFileUploadDoesNotKeepPutAway(t *testing.T) {
	t.Parallel()
	r := newPutAwayRig(t, Result{})
	p := r.settle(t)
	r.c.add(quiet - time.Minute)

	// A refused/failed upload writes nothing to disk and must not prevent put-away.
	completeFileUpload(t, r, "f_01020304-fail.png", Failed)

	r.c.add(2 * time.Minute)
	if j, _ := take(t, r.q, r.rn); j.ID != p.ID {
		t.Fatalf("took %s (%s), want put-away %s", j.ID, j.Kind, p.ID)
	}
}

func TestDiscardAfterFileUploadStillPutsAway(t *testing.T) {
	t.Parallel()
	r := newPutAwayRig(t, Result{})

	// Upload finishes before a later discard event with a higher record seq.
	completeFileUpload(t, r, "f_01020304-before.png", Finished)

	p := r.settle(t)
	r.c.add(quiet)
	if j, _ := take(t, r.q, r.rn); j.ID != p.ID {
		t.Fatalf("took %s (%s), want put-away %s", j.ID, j.Kind, p.ID)
	}
}

func TestInFlightFileUploadKeepsDuePutAway(t *testing.T) {
	t.Parallel()
	r := newPutAwayRig(t, Result{})
	r.wait = 5 * time.Second

	// Start an upload that is still in flight when a put-away is queued and
	// comes due before FolderWait expires the upload.
	fJob, err := r.q.AskFileBy(DefaultTeam, conA, r.ws, string(r.ws), "f_01020304-live.png", "image/png", []byte("png"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer r.q.DropFile(DefaultTeam, fJob.ID, fJob.Spec.FileKey)

	p := r.settle(t)
	r.c.add(r.wait)
	r.takeNone(t)
	kept(t, r.q, p.ID, KeptBusy)
}
