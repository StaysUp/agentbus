package jobs

// An agent's files on their way to a runner. The start of an attempt names each
// by path, hash and size (TurnAgent.Files), and the runner asks here for the
// bytes its agent's home does not hold.
//
// A runner may have only what its own current attempt was given at its start
// (queue.PinFiles). Any other hash is refused in the same words whether the store
// holds it or not, so a runner learns nothing of another agent's files. The hash
// goes in the body, never in the URL, which the request log writes.

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/staysup/agentbus/filestore"
	"github.com/staysup/agentbus/queue"
)

// FileAsk is the body of a runner's ask for one file's bytes.
type FileAsk struct {
	Number int    `json:"number" doc:"The attempt's number."`
	Hash   string `json:"hash" doc:"The file's hash, as the attempt's start named it in agent.files."`
}

// NotItsFile is the refusal of a hash the attempt's start did not name, held or
// not.
const NotItsFile = "this attempt's start named no file of that hash"

// NotWhole is the answer for a file the store does not hold as it was kept: no
// try again gives it, until somebody saves it again.
const NotWhole = "control's file store does not hold this file whole any more; save it again with PUT /api/v0/agents/{id}/files/{path}"

const noFileStore = "control's file store could not be read"

func (s *Server) attemptFile(w http.ResponseWriter, r *http.Request, rn queue.Runner) {
	var b FileAsk
	if !decode(r, &b) {
		fail(w, http.StatusBadRequest, "the body must be one JSON object with number and hash")
		return
	}
	named, err := s.cfg.Queue.NamesFile(rn.ID, r.PathValue("id"), b.Number, b.Hash)
	if err != nil {
		s.queueError(w, err)
		return
	}
	if !named {
		fail(w, http.StatusForbidden, NotItsFile)
		return
	}
	if s.cfg.Files == nil {
		fail(w, http.StatusInternalServerError, noFileStore)
		return
	}
	data, err := s.cfg.Files.Read(r.Context(), b.Hash)
	switch {
	case errors.Is(err, filestore.ErrNotFound), errors.Is(err, filestore.ErrDamaged):
		fail(w, http.StatusGone, NotWhole)
		return
	case err != nil:
		fail(w, http.StatusInternalServerError, noFileStore)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
}
