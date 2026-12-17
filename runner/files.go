package runner

// Session file placement, for a file job (queue.KindFile): fetches the
// uploaded image bytes held in memory on control for this attempt, writes
// them into the session's own files folder under Workdir (outside any copy,
// so no uploaded file enters a diff or an apply), and returns the file's
// path on this machine.

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
)

// Per-session disk quota for uploaded files on the runner.
const (
	maxSessionFiles          = 50
	maxSessionFileTotalBytes = 100 << 20 // 100 MiB
)

// fileNameShape is the strict shape of a stored session file name: plain
// ASCII, starting with an alphanumeric character, 1 to 128 bytes, no path
// separators and no leading dot.
var fileNameShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// fileWork handles a KindFile job for this machine.
func (r *Runner) fileWork(ctx context.Context, at *attempt) queue.Finish {
	ctx, stop := attemptContext(ctx, at)
	defer stop()
	refuse := func(status int, msg string) queue.Finish {
		return queue.Finish{Status: queue.Failed, Reason: queue.ReasonSetup,
			Result: mustJSON(queue.Result{Refused: msg, Status: status})}
	}
	if at.closing {
		return refuse(http.StatusConflict, "this workspace is closing; try again")
	}
	sp := at.job.Spec
	if r.cfg.Folders == nil || sp.Machine != r.cfg.Folders.Machine() {
		return refuse(http.StatusConflict, "this runner is not on the machine the job names")
	}
	if r.cfg.Workdir == "" {
		return refuse(http.StatusConflict, "this runner keeps no files folder")
	}
	ws := string(sp.FileWorkspace)
	if !run.SessionShape.MatchString(ws) || !run.SessionShape.MatchString(sp.FileSession) || !fileNameShape.MatchString(sp.FileName) {
		return refuse(http.StatusBadRequest, "this file job has an invalid workspace, session or file name")
	}
	workdir := r.cfg.Workdir
	if s, err := r.loadSpace(queue.Workspace{Space: ws}); err == nil {
		workdir = s.Workdir
	} else if !errors.Is(err, isolation.ErrNoSpace) {
		return refuse(http.StatusConflict, "this workspace's copy could not be read")
	}
	data, err := r.fetchAttemptFile(ctx, at)
	if err != nil {
		if ctx.Err() != nil {
			return queue.Finish{Status: queue.Cancelled}
		}
		return refuse(http.StatusConflict, err.Error())
	}
	r.fileMu.Lock()
	if ctx.Err() != nil {
		r.fileMu.Unlock()
		return queue.Finish{Status: queue.Cancelled}
	}
	path, err := writeSessionFile(ctx, workdir, ws, sp.FileSession, sp.FileName, data)
	r.fileMu.Unlock()
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return queue.Finish{Status: queue.Cancelled}
	}
	if errors.Is(err, errSessionFilesFull) {
		return refuse(http.StatusConflict, errSessionFilesFull.Error())
	}
	if err != nil {
		return refuse(http.StatusInternalServerError, "the session file could not be written on this machine")
	}
	return queue.Finish{Status: queue.Finished, Result: mustJSON(queue.Result{
		File: &queue.SessionFile{
			Path:      path,
			Name:      sp.FileName,
			Size:      int64(len(data)),
			MediaType: sp.FileMediaType,
		},
	})}
}

// fetchAttemptFile downloads the ephemeral bytes control holds for at.
func (r *Runner) fetchAttemptFile(ctx context.Context, at *attempt) ([]byte, error) {
	url := at.path("file") + "?number=" + strconv.Itoa(at.a.Number)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, errFileFetch
	}
	req.Header.Set("Authorization", "Bearer "+r.token)
	resp, err := r.short.Do(req)
	if err != nil {
		return nil, errFileFetch
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusConflict {
		return nil, errFileClosing
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errFileFetch
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, queue.MaxSessionFileBytes+1))
	if err != nil || len(data) == 0 || len(data) > queue.MaxSessionFileBytes {
		return nil, errFileFetch
	}
	return data, nil
}

type fixedErr string

func (e fixedErr) Error() string { return string(e) }

const (
	errFileFetch        fixedErr = "the uploaded file could not be fetched from control; send it again"
	errFileClosing      fixedErr = "this workspace is closing or was closed; try again"
	errSessionFilesFull fixedErr = "this session's files folder is full; maximum is 50 files or 100 MiB"
)

// writeSessionFile writes data into <workdir>/.files/<workspace>/<session>/<name>
// through an os.Root anchored at workdir, refusing any symlink along the path,
// refusing to overwrite an existing file, and enforcing the per-session quota.
// If ctx is cancelled before returning, the written file is removed through
// the same os.Root handle.
func writeSessionFile(ctx context.Context, workdir, workspace, session, name string, data []byte) (string, error) {
	return writeSessionFileWithQuota(ctx, workdir, workspace, session, name, data, maxSessionFiles, maxSessionFileTotalBytes)
}

func writeSessionFileWithQuota(ctx context.Context, workdir, workspace, session, name string, data []byte, maxCount int, maxBytes int64) (string, error) {
	if err := os.MkdirAll(workdir, 0o700); err != nil {
		return "", err
	}
	root, err := os.OpenRoot(workdir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	relDir := filepath.Join(".files", workspace, session)
	if err := root.MkdirAll(relDir, 0o700); err != nil {
		return "", err
	}
	sub, err := root.OpenRoot(relDir)
	if err != nil {
		return "", err
	}
	defer sub.Close()
	d, err := sub.Open(".")
	if err != nil {
		return "", err
	}
	entries, err := d.ReadDir(-1)
	_ = d.Close()
	if err != nil {
		return "", err
	}
	var count int
	var total int64
	for _, e := range entries {
		count++
		if fi, err := sub.Lstat(e.Name()); err == nil {
			total += fi.Size()
		}
	}
	if count >= maxCount || total+int64(len(data)) > maxBytes {
		return "", errSessionFilesFull
	}
	f, err := sub.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = sub.Remove(name)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = sub.Remove(name)
		return "", err
	}
	if ctx != nil && ctx.Err() != nil {
		_ = sub.Remove(name)
		return "", ctx.Err()
	}
	return filepath.Join(isolation.SessionFilesDir(workdir, workspace, session), name), nil
}
