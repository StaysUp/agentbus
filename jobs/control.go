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
	Known   bool   `json:"known" doc:"Control knows the machine the query named, a removed one too. False when it named none."`
}

// whoIsControl says which control this is, before a machine joins it or its
// runner starts.
func (s *Server) whoIsControl(w http.ResponseWriter, r *http.Request) {
	out := ControlAnswer{Control: s.cfg.Control}
	if m := r.URL.Query().Get("machine"); m != "" {
		if !queue.ConnectorShape.MatchString(m) {
			fail(w, http.StatusBadRequest, "machine must be con_ and 16 hex digits")
			return
		}
		var err error
		if out.Known, err = s.cfg.Queue.MachineKnown(queue.DefaultTeam, m); err != nil {
			s.internal(w)
			return
		}
	}
	writeJSON(w, http.StatusOK, out)
}
