package api

// GET and POST /api/v0/sessions/{id}/status: how the session's latest request
// stands. Control's queue owns it (queue/watchstatus.go): it sets working,
// waiting-for-approval, stopped, failed and the quiet input-required itself,
// from its own jobs, and records each change in the record after it commits.
// The same status for the same turn is stored once.
//
// A write names the version it read (DESIGN_PRINCIPLES #23): the status's
// ETag is the number of its latest change, and a write sends it back in
// If-Match, so the person and an agent marking one session cannot overwrite
// each other unseen. A turn token may leave it out: an agent sets its status
// through call_api, which sends no header, and its write is held to its own
// turn instead (409 once a later turn started).

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
)

// StatusRequest is the body of POST /api/v0/sessions/{id}/status.
type StatusRequest struct {
	Status event.SessionStatus `json:"status" doc:"working, answered, input-required, failed or rejected. waiting-for-approval and stopped are AgentBus's own and refused."`
}

// StatusNow is the answer to GET /api/v0/sessions/{id}/status.
type StatusNow struct {
	ID     string              `json:"id" doc:"The session."`
	Seq    int64               `json:"seq" doc:"The number of the change that set the status, counting up in control's queue; 0 when the session has none. Also the ETag."`
	Status event.SessionStatus `json:"status,omitempty" doc:"The session's status now. Absent when it has none."`
	Turn   string              `json:"turn,omitempty" doc:"The turn the status is tied to. Absent before the session's first turn."`
}

// StatusSet is the answer to POST /api/v0/sessions/{id}/status.
type StatusSet struct {
	ID      string              `json:"id" doc:"The session."`
	Seq     int64               `json:"seq" doc:"The number of the change that holds the status: the one stored, or the one already stored when nothing changed. Also the ETag."`
	Status  event.SessionStatus `json:"status" doc:"The session's status now."`
	Turn    string              `json:"turn,omitempty" doc:"The turn the status is tied to: the agent's own turn, else the session's latest. Absent before its first turn."`
	Changed bool                `json:"changed" doc:"True when the status changed (a session.status_changed follows in the record); false when the session already had this status for this turn."`
}

const (
	badStatus = "the body must be one JSON object with status: working, answered, input-required, failed or rejected"
	// The two statuses only AgentBus sets.
	statusNotSettable = "waiting-for-approval and stopped are set by AgentBus only; send working, answered, input-required, failed or rejected"
	// An agent says how its own session stands, never another's, whatever
	// else its authority reaches.
	turnStatusRefused = "a turn token sets the status of its own session only"
	statusStale       = "a later turn of the session has started: the status is that turn's to set"
	statusNoMatch     = "send If-Match with the ETag of GET /api/v0/sessions/{id}/status, or * to set it whatever it is"
	statusMoved       = "the session's status changed since the version in If-Match was read; GET it again and decide on what is there now"
	statusNotHere     = "this service records no session status: set it on control"
)

// statusETag is a status seq as an ETag.
func statusETag(w http.ResponseWriter, seq int64) {
	w.Header().Set("ETag", strconv.Quote(strconv.FormatInt(seq, 10)))
	w.Header().Set("Access-Control-Expose-Headers", "ETag")
}

// statusIfMatch is the status seq a write names in If-Match: queue.AnyStatus
// for *, and false when it names none or one that is not a status's ETag.
func statusIfMatch(r *http.Request) (int64, bool) {
	m := strings.TrimSpace(r.Header.Get("If-Match"))
	if m == "*" {
		return queue.AnyStatus, true
	}
	v, err := strconv.Unquote(m)
	if err != nil {
		return 0, false
	}
	seq, err := strconv.ParseInt(v, 10, 64)
	if err != nil || seq < 0 || strconv.FormatInt(seq, 10) != v {
		return 0, false
	}
	return seq, true
}

// GET /api/v0/sessions/{id}/status
func (a *API) getSessionStatus(w http.ResponseWriter, _ *http.Request, id string) {
	if _, found, err := a.workspaceOf(id); err != nil {
		a.internal(w)
		return
	} else if !found {
		writeError(w, http.StatusNotFound, "no such session")
		return
	}
	var now queue.SessionStatus
	if a.cfg.Queue != nil {
		var err error
		if now, err = a.cfg.Queue.SessionStatus(queue.DefaultTeam, id); err != nil {
			a.internal(w)
			return
		}
	}
	statusETag(w, now.N)
	writeJSON(w, http.StatusOK, StatusNow{ID: id, Seq: now.N, Status: event.SessionStatus(now.Status), Turn: now.Turn})
}

// POST /api/v0/sessions/{id}/status
func (a *API) setSessionStatus(w http.ResponseWriter, r *http.Request, id string) {
	// Only control records statuses: a runner's API has no queue, and a
	// status written to its store would never reach control's record
	// (Codex review t_2bd9562200c6a6bd).
	if a.cfg.Queue == nil {
		writeError(w, http.StatusNotFound, statusNotHere)
		return
	}
	c := callerOf(r)
	if c.Turn != "" && c.Session != id {
		writeError(w, http.StatusForbidden, turnStatusRefused)
		return
	}
	expected := queue.AnyStatus
	if r.Header.Get("If-Match") != "" || c.Turn == "" {
		seq, ok := statusIfMatch(r)
		if !ok {
			writeError(w, http.StatusPreconditionRequired, statusNoMatch)
			return
		}
		expected = seq
	}
	var body StatusRequest
	if !decodeObject(r, &body) || !body.Status.Valid() {
		writeError(w, http.StatusBadRequest, badStatus)
		return
	}
	if !body.Status.Settable() {
		writeError(w, http.StatusBadRequest, statusNotSettable)
		return
	}
	if _, found, err := a.workspaceOf(id); err != nil {
		a.internal(w)
		return
	} else if !found {
		writeError(w, http.StatusNotFound, "no such session")
		return
	}
	// An agent's status is its own turn's, judged by the queue's start
	// numbers, never by the record's latest turn.started, which lags behind
	// the runner's push: refused once a later turn of the session has
	// started. The check and the write are one queue transaction.
	by := &queue.By{Kind: event.ByPerson}
	if c.Turn != "" {
		by = &queue.By{Kind: event.ByAgent, Session: c.Session, Turn: c.Turn, Agent: c.Agent}
	}
	out, changed, err := a.cfg.Queue.SetStatus(queue.DefaultTeam, id, c.Turn, string(body.Status), by, expected)
	switch {
	case errors.Is(err, queue.ErrNotFound), errors.Is(err, queue.ErrSuperseded):
		writeError(w, http.StatusConflict, statusStale)
		return
	case errors.Is(err, queue.ErrStatusMoved):
		writeError(w, http.StatusPreconditionFailed, statusMoved)
		return
	case err != nil:
		a.internal(w)
		return
	}
	// The change reaches the record now, outside the queue's transaction,
	// so a read of the session after this answer shows it. The service's
	// drain loop would record it too (queue.DrainStatuses).
	if changed {
		_ = a.cfg.Queue.DrainStatuses()
	}
	statusETag(w, out.N)
	writeJSON(w, http.StatusOK, StatusSet{ID: id, Seq: out.N, Status: event.SessionStatus(out.Status), Turn: out.Turn, Changed: changed})
}
