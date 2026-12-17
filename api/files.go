package api

// Session file upload: POST /api/v0/sessions/{id}/files places one image
// into the session's own folder on its machine and returns its path, so the
// client can include that path in a turn's prompt. Control never touches a
// folder and stores neither the image bytes nor the host path on disk: the
// runner of the session's machine takes an ephemeral file job (queue.KindFile),
// fetches the bytes held in control's memory, writes them into the session's
// own read-only files folder, and returns the path. The job is dropped once
// read (following homefiles.go and turnprocesses.go).

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"strings"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
)

// Fixed wording of the session files route.
const (
	fileNoQueue   = "this service keeps no job queue"
	fileNoWS      = "this session has no workspace to place files in"
	filePendingWS = "this session's workspace is still being created; try again once it is ready"
	fileDirect    = "this session works directly in your folder; only Copy and Sandbox workspaces have a session files folder"
	fileClosed    = "this session is closed; it takes no more files"
	fileNoMachine = "this session has no machine to place files on"
	fileOffline   = "the session's machine is offline; start agentbus runner there, and try again"
	fileSlow      = "the session's machine did not answer within 15 seconds; try again"
	fileFailed    = "the session's machine could not save the file"
	fileTooLarge  = "file is too large; maximum size is 10 MiB"
	fileEmpty     = "file body is empty"
	fileBadType   = "file must be a PNG, JPEG, GIF or WebP image"
	fileBadHeader = "Content-Type must be image/png, image/jpeg, image/gif, image/webp or application/octet-stream"
	fileMismatch  = "file content does not match Content-Type"
	fileBadName   = "name must be sent at most once"
	fileBusy      = "too many file uploads are in flight; wait and retry"
)

var allowedImageExt = map[string]string{
	"image/png":  ".png",
	"image/jpeg": ".jpg",
	"image/gif":  ".gif",
	"image/webp": ".webp",
}

// POST /api/v0/sessions/{id}/files.
func (a *API) uploadSessionFile(w http.ResponseWriter, r *http.Request, id string) {
	if a.cfg.Queue == nil {
		writeError(w, http.StatusNotFound, fileNoQueue)
		return
	}
	names := r.URL.Query()["name"]
	if len(names) > 1 {
		writeError(w, http.StatusBadRequest, fileBadName)
		return
	}
	rawName := ""
	if len(names) == 1 {
		rawName = names[0]
		if len(rawName) > 255 || strings.ContainsRune(rawName, 0) {
			writeError(w, http.StatusBadRequest, "name must be at most 255 bytes with no NUL byte")
			return
		}
	}
	claimedType, ok := parseUploadContentType(r.Header.Get("Content-Type"))
	if !ok {
		writeError(w, http.StatusBadRequest, fileBadHeader)
		return
	}
	ws, found, err := a.cfg.Store.WorkspaceOf(ids.SessionID(id))
	if err != nil {
		a.internal(w)
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "no such session")
		return
	}
	wsp, awaits, _, wok, err := a.workspaceOrPending(ws)
	if err != nil {
		a.internal(w)
		return
	}
	switch {
	case !wok:
		writeError(w, http.StatusConflict, fileNoWS)
		return
	case awaits != "":
		writeError(w, http.StatusConflict, filePendingWS)
		return
	case !wsp.Sandbox:
		writeError(w, http.StatusConflict, fileDirect)
		return
	case wsp.Closed != nil:
		writeError(w, http.StatusConflict, fileClosed)
		return
	case wsp.Machine == "":
		writeError(w, http.StatusConflict, fileNoMachine)
		return
	}
	seen, err := a.cfg.Queue.MachineSeen(queue.DefaultTeam, wsp.Machine)
	if err != nil {
		a.internal(w)
		return
	}
	if !seen {
		writeError(w, http.StatusServiceUnavailable, fileOffline)
		return
	}
	if r.ContentLength > queue.MaxSessionFileBytes {
		writeError(w, http.StatusRequestEntityTooLarge, fileTooLarge)
		return
	}
	reserve := int64(queue.MaxSessionFileBytes)
	if r.ContentLength > 0 {
		reserve = r.ContentLength
	}
	slot, err := a.cfg.Queue.ReserveFile(reserve)
	if errors.Is(err, queue.ErrTooManyFileBytes) {
		writeError(w, http.StatusTooManyRequests, fileBusy)
		return
	}
	if err != nil {
		a.internal(w)
		return
	}
	defer slot.Release()
	data, err := io.ReadAll(r.Body)
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		writeError(w, http.StatusRequestEntityTooLarge, fileTooLarge)
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "the request body could not be read")
		return
	}
	if len(data) == 0 {
		writeError(w, http.StatusBadRequest, fileEmpty)
		return
	}
	if len(data) > queue.MaxSessionFileBytes {
		writeError(w, http.StatusRequestEntityTooLarge, fileTooLarge)
		return
	}
	mediaType, ok := detectImageMediaType(data)
	if !ok {
		writeError(w, http.StatusBadRequest, fileBadType)
		return
	}
	if claimedType != "" && claimedType != mediaType {
		writeError(w, http.StatusBadRequest, fileMismatch)
		return
	}
	storedName := sessionFileName(rawName, mediaType)
	job, err := a.cfg.Queue.AskFileWithSlot(slot, queue.DefaultTeam, wsp.Machine, ids.WorkspaceID(wsp.ID), id, storedName, mediaType, data, callerOf(r).actor())
	switch {
	case writeRevoked(w, err):
		return
	case errors.Is(err, queue.ErrSessionClosed):
		writeError(w, http.StatusConflict, fileClosed)
		return
	case errors.Is(err, queue.ErrTooManyFileBytes) || errors.Is(err, queue.ErrFull):
		writeError(w, http.StatusTooManyRequests, fileBusy)
		return
	case err != nil:
		a.internal(w)
		return
	}
	defer func() {
		_, _ = a.cfg.Queue.Cancel(queue.DefaultTeam, job.ID)
		_ = a.cfg.Queue.DropFile(queue.DefaultTeam, job.ID, job.Spec.FileKey)
	}()
	done, err := a.awaitHome(r, job)
	if err != nil || done.Ended == nil {
		switch {
		case r.Context().Err() != nil:
			if a.revoked(r) {
				writeError(w, http.StatusUnauthorized, "a valid bearer token is required")
			}
		case err != nil:
			a.internal(w)
		default:
			writeError(w, http.StatusGatewayTimeout, fileSlow)
		}
		return
	}
	res, _ := queue.ReadResult(done.Result)
	file, held := a.cfg.Queue.FileShown(job.ID)
	if done.State != queue.Finished || !held {
		if done.Reason == queue.ReasonRevoked {
			writeError(w, http.StatusUnauthorized, "a valid bearer token is required")
			return
		}
		status := res.Status
		if status < 400 || status > 599 {
			status = http.StatusConflict
		}
		msg := res.Refused
		if msg == "" {
			msg = fileFailed
		}
		writeError(w, status, msg)
		return
	}
	writeJSON(w, http.StatusCreated, file)
}

// parseUploadContentType checks an optional Content-Type header, returning
// the claimed image media type ("" for absent or application/octet-stream)
// and whether the header is accepted.
func parseUploadContentType(raw string) (string, bool) {
	if strings.TrimSpace(raw) == "" {
		return "", true
	}
	mt, _, err := mime.ParseMediaType(raw)
	if err != nil {
		return "", false
	}
	if mt == "application/octet-stream" {
		return "", true
	}
	if _, ok := allowedImageExt[mt]; ok {
		return mt, true
	}
	return "", false
}

// detectImageMediaType sniffs data's magic bytes and returns one of the
// allowed image media types.
func detectImageMediaType(data []byte) (string, bool) {
	mt := http.DetectContentType(data)
	if _, ok := allowedImageExt[mt]; ok {
		return mt, true
	}
	return "", false
}

// sessionFileName produces a collision-free, strictly ASCII file name with
// an extension matching mediaType.
func sessionFileName(raw, mediaType string) string {
	ext := allowedImageExt[mediaType]
	// Strip any path segments regardless of separator.
	raw = strings.ReplaceAll(raw, "\\", "/")
	base := path.Base(strings.TrimSpace(raw))
	if base == "." || base == "/" || base == ".." {
		base = ""
	}
	// Strip existing extension so we can enforce one matching mediaType.
	if i := strings.LastIndexByte(base, '.'); i > 0 {
		origExt := strings.ToLower(base[i:])
		if mediaType == "image/jpeg" && origExt == ".jpeg" {
			ext = ".jpeg"
		}
		base = base[:i]
	}
	var stem strings.Builder
	for i := 0; i < len(base) && stem.Len() < 64; i++ {
		c := base[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if isAlpha || isDigit || c == '-' || c == '_' || c == '.' {
			stem.WriteByte(c)
		} else if c == ' ' {
			stem.WriteByte('-')
		}
	}
	cleaned := strings.Trim(stem.String(), ".-_")
	if cleaned == "" {
		cleaned = "image"
	}
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	return "f_" + hex.EncodeToString(rnd[:]) + "-" + cleaned + ext
}
