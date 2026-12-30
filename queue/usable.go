package queue

// Whether a turn or a command may run where its job says. Three facts say so, and
// each lists what this version runs, so whatever it does not know is refused and
// never taken for a turn in the person's folder:
//
//   - the job, as it was stored, holds only fields this version knows (readSpec):
//     one it would drop may be the very one that kept the work out of the folder;
//   - the queue's row of the workspace is a folder's or a scratch's;
//   - the record has the workspace as one whose turns run in its folder
//     (ReadPlaceWith).
//
// A job is asked as it is made, and again as it starts (Start), since an older or a
// later release may have queued it. Control ends it there, whatever runner took it.

import (
	"bytes"
	"encoding/json"

	"github.com/staysup/agentbus/ids"
)

// Why a turn or a command does not run. Fixed wording.
const (
	// PlaceNotUsable: its session's workspace is of a kind this version does not run.
	PlaceNotUsable = "This session's workspace is of a kind this version of AgentBus does not run, so the session takes no more turns. " +
		"Start a new session."
	// JobNotKnown: the job, as stored, holds what this version does not know.
	JobNotKnown = "Another version of AgentBus queued this, and this version does not know all it asks for, so nothing ran. Send it again."
)

// readSpec is a job's spec as it is stored. One with a field this version does not
// know is read as far as it goes, for the record's sake, and marked (Spec.NotUsable).
// Only what control stored is read so: on the wire a newer control may say more
// than its runner knows, and the runner protocol answers for that.
func readSpec(raw string) (spec Spec) {
	d := json.NewDecoder(bytes.NewReader([]byte(raw)))
	d.DisallowUnknownFields()
	if d.Decode(&spec) == nil {
		return spec
	}
	spec = Spec{}
	_ = json.Unmarshal([]byte(raw), &spec)
	spec.NotUsable = JobNotKnown
	return spec
}

// PlaceReader says whether turns run in workspace ws, by control's record. One the
// record does not hold is: a scratch's, or a session's from before workspaces.
type PlaceReader func(ws ids.WorkspaceID) (bool, error)

// ReadPlaceWith sets how the queue reads whether a workspace takes turns. Set it
// before the queue is used. A queue without one goes by the job and its row alone.
func (q *Queue) ReadPlaceWith(r PlaceReader) { q.place = r }

// placeRefusal is why no turn or command of spec runs in the workspace whose row is
// w (nil when the queue has none), or "".
func placeRefusal(spec Spec, w *Workspace) string {
	if w != nil && w.Kind != WorkspaceFolder && w.Kind != WorkspaceScratch {
		return PlaceNotUsable
	}
	return spec.NotUsable
}
