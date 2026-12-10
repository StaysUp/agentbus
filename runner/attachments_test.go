package runner

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/blobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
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
