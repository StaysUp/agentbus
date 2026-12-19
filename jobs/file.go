package jobs

import (
	"net/http"
	"strconv"

	"github.com/staysup/agentbus/queue"
)

// GET /api/v0/runner/attempts/{id}/file?number=N: streams the uploaded file
// bytes held in memory for a KindFile job to the runner that owns the current
// running attempt.
func (s *Server) attemptFile(w http.ResponseWriter, r *http.Request, rn queue.Runner) {
	number, err := strconv.Atoi(r.URL.Query().Get("number"))
	if err != nil || number <= 0 {
		fail(w, http.StatusBadRequest, "number is required")
		return
	}
	job, err := s.cfg.Queue.Current(rn.ID, r.PathValue("id"), number)
	if err != nil {
		s.queueError(w, err)
		return
	}
	if job.Kind != queue.KindFile {
		fail(w, http.StatusNotFound, "this attempt carries no file")
		return
	}
	closed, err := s.cfg.Queue.FileClosedSince(job.Team, job.Spec.FileWorkspace, job.Created)
	if err != nil {
		fail(w, http.StatusInternalServerError, "the workspace state could not be checked")
		return
	}
	if closed {
		fail(w, http.StatusConflict, "this workspace is closing or was closed")
		return
	}
	data, _, ok := s.cfg.Queue.PendingFile(job.Spec.FileKey)
	if !ok {
		fail(w, http.StatusNotFound, "this file is no longer held")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
