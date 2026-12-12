package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/blobs"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/testwait"
)

func TestMaterializeAttachmentsAndCleanup(t *testing.T) {
	bs, err := blobs.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	wantBytes := []byte("png-data-here")
	hash, err := bs.PutBytes(wantBytes)
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{cfg: Config{Blobs: bs}}

	// Walled Copy turn places files inside <Temp>/<session>/attachments-<turn>-*
	// so they stay inside Wall.Keep and outside the project copy.
	tempRoot := t.TempDir()
	at := &attempt{job: queue.Job{
		Turn: "t_att1",
		Spec: queue.Spec{
			Attachments: []queue.Attachment{{
				ID: "att_1", SHA256: hash, MediaType: "image/png", Name: "../bad name (1).png", Size: int64(len(wantBytes)),
			}},
		},
	}}
	req := run.Request{Copy: true, Temp: tempRoot, Session: "s_wall"}
	files, cleanup, err := r.materializeAttachments(context.Background(), at, req)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("got %d files, want 1", len(files))
	}
	wantPrefix := filepath.Join(tempRoot, "s_wall", "attachments-t_att1-")
	if !strings.HasPrefix(files[0].Path, wantPrefix) {
		t.Errorf("materialized path = %q, want prefix %q", files[0].Path, wantPrefix)
	}
	if !strings.HasSuffix(files[0].Path, ".png") {
		t.Errorf("materialized path = %q, want .png suffix", files[0].Path)
	}
	gotBytes, err := os.ReadFile(files[0].Path)
	if err != nil || !bytes.Equal(gotBytes, wantBytes) {
		t.Fatalf("read materialized = %q, %v; want %q", gotBytes, err, wantBytes)
	}
	attDir := filepath.Dir(files[0].Path)
	cleanup()
	if _, err := os.Stat(attDir); !os.IsNotExist(err) {
		t.Errorf("cleanup did not remove %q: %v", attDir, err)
	}
}

type blockingBlobSource struct {
	startedOnce sync.Once
	started     chan struct{}
}

func (b *blockingBlobSource) Open(ctx context.Context, _ string) (io.ReadCloser, error) {
	b.startedOnce.Do(func() { close(b.started) })
	<-ctx.Done()
	return nil, ctx.Err()
}

// Stopping a turn while its attachment blob download is stalled cancels the
// materialization context immediately, finishes the attempt as cancelled via
// setupStopped, and never starts the agent engine.
func TestMaterializeAttachmentsCancelStopsAttempt(t *testing.T) {
	blobSrc := &blockingBlobSource{started: make(chan struct{})}
	var mu sync.Mutex
	var finished queue.Finish
	finishCh := make(chan struct{})
	var finishOnce sync.Once

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/start"):
			_ = json.NewEncoder(w).Encode(jobs.AttemptStarted{})
		case strings.HasSuffix(r.URL.Path, "/heartbeat"):
			cancel := false
			select {
			case <-blobSrc.started:
				cancel = true
			default:
			}
			_ = json.NewEncoder(w).Encode(jobs.AttemptBeat{Cancel: cancel})
		case strings.HasSuffix(r.URL.Path, "/finish"):
			var f queue.Finish
			_ = json.NewDecoder(r.Body).Decode(&f)
			mu.Lock()
			finished = f
			mu.Unlock()
			finishOnce.Do(func() { close(finishCh) })
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		}
	}))
	defer srv.Close()

	r := &Runner{
		cfg: Config{
			Queue:   srv.URL,
			Blobs:   blobSrc,
			Workdir: t.TempDir(),
			Logf:    t.Logf,
		},
		short:     srv.Client(),
		token:     "tok",
		id:        "rn_test",
		heartbeat: 5 * time.Millisecond,
	}

	job := queue.Job{
		ID:      "job_att_cancel",
		Kind:    queue.KindTurn,
		Session: "s_att_cancel",
		Turn:    "t_att_cancel",
		Spec: queue.Spec{
			Harness: "claude",
			Folder:  t.TempDir(),
			Prompt:  "look",
			Attachments: []queue.Attachment{{
				ID:        "att_1111111111111111",
				SHA256:    strings.Repeat("a", 64),
				MediaType: "image/png",
				Name:      "slow.png",
				Size:      128,
			}},
		},
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		r.work(context.Background(), job, queue.Attempt{ID: "at_att_cancel", Number: 1})
	}()

	testwait.Recv(t, "attachment download to start", blobSrc.started)
	testwait.Recv(t, "work to finish after cancel", done)
	testwait.Recv(t, "finish report to control", finishCh)

	mu.Lock()
	got := finished
	mu.Unlock()
	if got.Status != queue.Cancelled {
		t.Fatalf("finish status = %q (reason=%q result=%s), want %q", got.Status, got.Reason, string(got.Result), queue.Cancelled)
	}
}
