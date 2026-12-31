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
	"strconv"

	"github.com/staysup/agentbus/event"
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

// CommandNoMode is why a command (shell) is refused on a folder with no
// workspace: a command has no mode to pick one by, and it is never put in the
// person's folder without their asking.
const CommandNoMode = "A command on a folder needs a workspace, and nothing ran. " +
	"To run it in the folder itself, make a workspace on that folder (POST /api/v0/workspaces with mode direct) " +
	"and run the command in a session there. Or send no folder: it runs in a scratch of its own."

// AgentNotForFolders is why an agent whose mode is not direct does no work on a
// folder. It is never put in the folder as it is for it: nobody chose that. agent is
// what it is called.
func AgentNotForFolders(agent string) string {
	return event.Named("Agent "+strconv.Quote(agent), "This agent", func(agent string) string {
		return agent + " was saved in a mode this version of AgentBus does not run on a folder, so it does no work there. " +
			"Your folder is unchanged. Make a new agent from Packages."
	})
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

// turnRefusal is why a job of kind with spec, in session ("" for one it opens),
// may not be made, or start, or nil: nothing runs where it would, or its agent does
// not work there (ModeRefusal). Every way to make a turn asks it: a caller's, a
// timer's and a step's (createAt), a delivered result (deliver) and one that goes on
// (continueTurn). So does Start.
func (q *Queue) turnRefusal(db querier, team, kind string, spec Spec, session ids.SessionID) (*ModeRefused, error) {
	return q.placedRefusal(db, nil, team, kind, spec, session)
}

// places is what turnRefusal reads of each workspace, by its key, for one call
// of one team that asks it of many jobs, as offering a turn its notes and
// claiming them do (noteLive): the workspace's row in the queue, and whether
// control's record says turns run there. Each is read once for the call; the
// rule asked of each job is the same.
type places map[ids.WorkspaceID]*place

type place struct {
	w            *Workspace
	runs, placed bool // placed: q.place was asked, and runs is its answer
}

// placedRefusal is turnRefusal, its reads kept in seen (nil keeps none).
func (q *Queue) placedRefusal(db querier, seen places, team, kind string, spec Spec, session ids.SessionID) (*ModeRefused, error) {
	if kind != KindTurn && kind != KindExec {
		return nil, nil
	}
	ws := CopyKey(spec.Workspace, string(session))
	p := seen[ws]
	if p == nil {
		w, err := workspaceOf(db, Job{Team: team, Session: string(session), Spec: spec})
		if err != nil {
			return nil, err
		}
		p = &place{w: w}
		if seen != nil {
			seen[ws] = p
		}
	}
	if ws != "" && spec.Scratch == "" && q.place != nil {
		if !p.placed {
			runs, err := q.place(ws)
			if err != nil {
				return nil, err
			}
			p.runs, p.placed = runs, true
		}
		if !p.runs {
			spec.NotUsable = PlaceNotUsable
		}
	}
	return turnRefusalIn(kind, spec, p.w), nil
}

// turnRefusalIn is turnRefusal of a turn or a command by its spec and its
// workspace's row, w, read already.
func turnRefusalIn(kind string, spec Spec, w *Workspace) *ModeRefused {
	if why := placeRefusal(spec, w); why != "" {
		return &ModeRefused{Why: why}
	}
	return ModeRefusal(kind, spec)
}

// TurnRefusal is turnRefusal of a turn not asked for yet, for a caller that
// refuses before it makes anything of its own.
func (q *Queue) TurnRefusal(team string, spec Spec, session ids.SessionID) (*ModeRefused, error) {
	return q.turnRefusal(q.rd, team, KindTurn, spec, session)
}
