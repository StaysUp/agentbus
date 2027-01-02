package jobs

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"regexp"

	"github.com/staysup/agentbus/queue"
)

// ControlShape is a control's id.
var ControlShape = regexp.MustCompile(`^ctl_[0-9a-f]{16}$`)

// ControlID is the id of the control whose record's owner is owner. It is as
// stable as the record, whatever address control is reached by, and another
// record is another control. Made from the owner's id by a hash, since anyone
// who reaches control may read it.
func ControlID(owner string) string {
	sum := sha256.Sum256([]byte("agentbus control\x00" + owner))
	return "ctl_" + hex.EncodeToString(sum[:8])
}

// ControlAnswer is the answer to GET /api/v0/runner/join.
type ControlAnswer struct {
	Control string `json:"control" doc:"Control's id (ctl_ and 16 hex digits): the same at every address control is reached by. A machine keeps one runner folder for each control it joins, and finds it by this."`
	Known   bool   `json:"known" doc:"The proof in the query is of the token of a runner this control let in, a removed one's too. False with no proof."`
}

// proofShape is queue.RunnerProof's.
var proofShape = regexp.MustCompile(`^[0-9a-f]{64}$`)

// whoIsControl says which control this is, before a machine joins it or its
// runner starts. It takes no token, so it tells of a machine only to who proves
// that they hold its runner's token: never by a machine's id, which is no secret.
func (s *Server) whoIsControl(w http.ResponseWriter, r *http.Request) {
	out := ControlAnswer{Control: s.cfg.Control}
	if p := r.URL.Query().Get("proof"); p != "" {
		if !proofShape.MatchString(p) {
			fail(w, http.StatusBadRequest, "proof must be 64 hex digits")
			return
		}
		var err error
		if out.Known, err = s.cfg.Queue.Proves(queue.DefaultTeam, s.cfg.Control, p); err != nil {
			s.internal(w)
			return
		}
	}
	writeJSON(w, http.StatusOK, out)
}
