package runner

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/folders"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/queue"
)

func TestWriteSessionFilePermissionsAndContainment(t *testing.T) {
	t.Parallel()
	wd := t.TempDir()
	data := []byte("\x89PNG\r\n\x1a\nhello")
	p, err := writeSessionFile(wd, "ws_1", "ses_1", "f_12345678-shot.png", data)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("content mismatch: got %q", got)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 0600", fi.Mode().Perm())
	}
	// Refuses to overwrite an existing file (O_EXCL).
	if _, err := writeSessionFile(wd, "ws_1", "ses_1", "f_12345678-shot.png", data); err == nil {
		t.Fatal("expected O_EXCL error overwriting existing session file")
	}
	// Refuses symlink escape inside Workdir via os.Root.
	outside := t.TempDir()
	wd2 := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(wd2, ".files")); err != nil {
		t.Fatal(err)
	}
	if _, err := writeSessionFile(wd2, "ws_1", "ses_1", "f_12345678-shot.png", data); err == nil {
		t.Fatal("expected error writing through symlinked .files dir")
	}
}

func TestWriteSessionFileQuota(t *testing.T) {
	t.Parallel()
	wd := t.TempDir()
	// Count cap.
	if _, err := writeSessionFileWithQuota(wd, "ws_q", "ses_c", "f_1.png", []byte("aaaa"), 2, 1024); err != nil {
		t.Fatal(err)
	}
	if _, err := writeSessionFileWithQuota(wd, "ws_q", "ses_c", "f_2.png", []byte("bbbb"), 2, 1024); err != nil {
		t.Fatal(err)
	}
	if _, err := writeSessionFileWithQuota(wd, "ws_q", "ses_c", "f_3.png", []byte("cccc"), 2, 1024); !errors.Is(err, errSessionFilesFull) {
		t.Fatalf("count cap: got %v, want errSessionFilesFull", err)
	}
	// Byte cap.
	if _, err := writeSessionFileWithQuota(wd, "ws_q", "ses_b", "f_1.png", []byte("123456"), 10, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := writeSessionFileWithQuota(wd, "ws_q", "ses_b", "f_2.png", []byte("12345"), 10, 10); !errors.Is(err, errSessionFilesFull) {
		t.Fatalf("byte cap: got %v, want errSessionFilesFull", err)
	}
}

func TestDirectWorkspaceCleanRemovesSessionFiles(t *testing.T) {
	t.Parallel()
	wd := t.TempDir()
	oldWD := t.TempDir()
	ws := "ws_direct00000001"
	p1, err := writeSessionFile(wd, ws, "ses_1", "f_11111111-shot.png", []byte("png1"))
	if err != nil {
		t.Fatal(err)
	}
	p2, err := writeSessionFile(oldWD, ws, "ses_1", "f_22222222-shot.png", []byte("png2"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v0/runner/removed" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	r := &Runner{
		cfg:   Config{Queue: srv.URL, Workdir: wd, OldWorkdirs: []string{oldWD}, Logf: t.Logf},
		short: srv.Client(),
	}
	r.clean(context.Background(), queue.Workspace{Kind: queue.WorkspaceFolder, Session: ws})
	if _, err := os.Stat(p1); !os.IsNotExist(err) {
		t.Fatalf("expected file in Workdir removed on Direct clean, stat err=%v", err)
	}
	if _, err := os.Stat(p2); !os.IsNotExist(err) {
		t.Fatalf("expected file in OldWorkdirs removed on Direct clean, stat err=%v", err)
	}
}

func TestFileWorkUsesOldWorkdirAndRefusesClosing(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldWD := t.TempDir()
	newWD := t.TempDir()
	ws := "ws_oldwd000000001"
	b, ok := isolation.Get("copy")
	if !ok {
		t.Fatal("copy backend missing")
	}
	s, err := b.Open(isolation.Request{ID: ws, Workdir: oldWD, Folder: src})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close(s) })

	pngBytes := []byte("\x89PNG\r\n\x1a\noldwd")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(pngBytes)
	}))
	t.Cleanup(srv.Close)

	reg, err := folders.Open(filepath.Join(t.TempDir(), "folders.json"))
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{
		cfg: Config{
			Queue:       srv.URL,
			Workdir:     newWD,
			OldWorkdirs: []string{oldWD},
			Folders:     reg,
			Logf:        t.Logf,
		},
		short: srv.Client(),
	}
	at := &attempt{
		r: r,
		job: queue.Job{
			ID:   "job_file_old",
			Kind: queue.KindFile,
			Spec: queue.Spec{
				Machine:       reg.Machine(),
				FileWorkspace: ids.WorkspaceID(ws),
				FileSession:   "ses_1",
				FileName:      "f_abcd1234-shot.png",
				FileMediaType: "image/png",
			},
		},
		a:      queue.Attempt{ID: "att_1", Number: 1},
		cancel: make(chan struct{}),
		stale:  make(chan struct{}),
	}
	fin := r.fileWork(context.Background(), at)
	if fin.Status != queue.Finished {
		t.Fatalf("expected Finished, got %+v", fin)
	}
	res, err := queue.ReadResult(fin.Result)
	if err != nil || res.File == nil {
		t.Fatalf("ReadResult: err=%v res=%+v", err, res)
	}
	if !strings.HasPrefix(res.File.Path, oldWD+string(filepath.Separator)) {
		t.Fatalf("expected path inside oldWD %q, got %q", oldWD, res.File.Path)
	}
	if _, err := os.Stat(isolation.FilesDir(newWD, ws)); !os.IsNotExist(err) {
		t.Fatalf("file should not be written in newWD when copy lives in oldWD")
	}

	// Refuses when holdCopy marked the attempt closing.
	closingAt := &attempt{
		r:       r,
		job:     at.job,
		a:       at.a,
		closing: true,
		cancel:  make(chan struct{}),
		stale:   make(chan struct{}),
	}
	finClose := r.fileWork(context.Background(), closingAt)
	if finClose.Status != queue.Failed {
		t.Fatalf("expected Failed when closing, got %+v", finClose)
	}
	resClose, _ := queue.ReadResult(finClose.Result)
	if resClose.Status != http.StatusConflict {
		t.Fatalf("expected 409 when closing, got %+v", resClose)
	}
}
