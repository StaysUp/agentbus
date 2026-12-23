package api

// POST /api/v0/workspaces with from: a workspace made from another
// workspace's copy, as that copy was at one of its checkpoints
// (plans/DESIGN_one_writer.md section 2). Control only records it: the
// workspace's first turn makes its copy, on the runner that holds the source's
// copy (queue's forkTake, isolation's fork.go). Its folders, machine and mode
// are the source's; its changes stay in the record and are never applied to
// the folders, since its copy did not start from them.

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/store"
)

// WorkspaceFromRequest is the from of POST /api/v0/workspaces.
type WorkspaceFromRequest struct {
	Workspace  string `json:"workspace,omitempty" doc:"The workspace whose copy the new one is made from (ws_ and 16 hex digits). It must work in a copy (mode copy or sandbox) and not be closed. Required with checkpoint; without checkpoint, absent or your own turn's workspace."`
	Checkpoint string `json:"checkpoint,omitempty" doc:"The checkpoint of that copy the new copy starts from: base (the copy as it was first made), or a turn of that workspace that changed files. 1 to 128 characters of A-Z, a-z, 0-9 and . _ -. Absent, for an agent's turn token only: AgentBus records your own turn's copy as it is now, inside this call, and the new copy starts from that (the call waits for your turn's runner, up to 30 seconds). Your workspace working in its folder as it is (mode direct) has no copy to record: the new workspace then works in the same folders as they are."`
}

// checkpointShape is a checkpoint's name as a copy keeps it: base or a turn
// id, a valid git ref name (isolation's checkpointName and gitRefSafe).
var checkpointShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

func checkpointOK(name string) bool {
	return checkpointShape.MatchString(name) && !strings.Contains(name, "..") &&
		!strings.HasSuffix(name, ".") && !strings.HasSuffix(name, ".lock")
}

// Refusals of a workspace made from another's copy. Fixed wording.
const (
	badFrom          = "from must be an object with workspace (ws_...) and checkpoint (base, or a turn of that workspace that changed files)"
	fromWithFolders  = "send from, or folder, folder_ref or folders, not both: a workspace made from another's copy has that workspace's folders"
	fromDirect       = "a workspace made from another's copy works in a copy: mode must be copy or sandbox, or left out"
	fromMode         = "a workspace made from another's copy has that workspace's mode: leave mode out, or send that mode"
	fromNoWorkspace  = "from names no workspace"
	fromNotCopy      = "from names a workspace that works in its folder as it is, so it has no copy to make one from"
	fromClosed       = "from names a workspace that is closed, so it has no copy to make one from"
	fromMachine      = "machine must be the machine of the workspace named in from, or left out"
	fromOutsideReach = "a turn token makes a workspace only from a workspace in its authority"
	fromConflict     = "idempotency_key already made a workspace with other fields; send a new key"
	fromNowTurns     = "from with no checkpoint records your own turn's copy as it is now, so only an agent's turn token may send it"
	fromNowOwn       = "from with no checkpoint records your own turn's copy: name no workspace, or your own"
	fromNowStopped   = "your turn is not running on a runner now, so its copy cannot be recorded"
	fromNowSlow      = "your turn's runner did not record its copy in time; nothing was made, send it again"
)

// createForkWorkspace serves POST /api/v0/workspaces with from.
func (a *API) createForkWorkspace(w http.ResponseWriter, r *http.Request, body WorkspaceRequest) {
	f := body.From
	switch {
	case body.Folder != "" || body.FolderRef != "" || len(body.Folders) > 0:
		writeError(w, http.StatusBadRequest, fromWithFolders)
		return
	case f.Checkpoint == "" && f.Workspace != "" && !sessionID.MatchString(f.Workspace),
		f.Checkpoint != "" && (!sessionID.MatchString(f.Workspace) || !checkpointOK(f.Checkpoint)):
		writeError(w, http.StatusBadRequest, badFrom)
		return
	case body.mode() == store.ModeDirect:
		writeError(w, http.StatusBadRequest, fromDirect)
		return
	case body.Machine != "" && !queue.ConnectorShape.MatchString(body.Machine):
		writeError(w, http.StatusBadRequest, "machine must be "+queue.ConnectorShape.String())
		return
	}
	c := callerOf(r)
	now := f.Checkpoint == ""
	if now {
		// The caller's own turn's copy, as it is now: only a turn has one.
		if c.Turn == "" || c.Session == "" {
			writeError(w, http.StatusForbidden, fromNowTurns)
			return
		}
		own, found, err := a.workspaceOf(c.Session)
		if err != nil {
			a.internal(w)
			return
		}
		if !found {
			writeError(w, http.StatusConflict, commandNoWorkspace)
			return
		}
		if f.Workspace != "" && f.Workspace != string(own) {
			writeError(w, http.StatusBadRequest, fromNowOwn)
			return
		}
		f.Workspace = string(own)
	}
	src := ids.WorkspaceID(f.Workspace)
	// The new copy holds the source's files, so making it reads the source:
	// a turn token may make one only from a workspace it may read.
	may, err := c.May(run.ActRead, run.InWorkspace(src))
	if err != nil {
		a.internal(w)
		return
	}
	if !may {
		writeError(w, http.StatusForbidden, fromOutsideReach)
		return
	}
	maker := c.origin()
	// The mode asked for is part of the request: a retry under the same key
	// that names another mode is another request (409), never the earlier
	// workspace handed back past the mode check. One that names none hashes
	// as before.
	parts := []string{"from", f.Workspace, f.Checkpoint, body.Machine}
	if body.Mode != "" {
		parts = append(parts, "mode", body.Mode)
	}
	hash := body.hashOr(requestHash(withMaker(parts, maker)...))
	id := queue.NewID("ws_")
	a.idempotentCreate(w, r, event.WorkspaceCreated, "$.workspace", body.IdempotencyKey, hash, fromConflict, id,
		func() (event.Event, bool) {
			ws, found, err := a.cfg.Store.Workspace(src)
			switch {
			case err != nil:
				a.internal(w)
				return event.Event{}, false
			case !found:
				writeError(w, http.StatusNotFound, fromNoWorkspace)
				return event.Event{}, false
			case !ws.Sandbox && !now:
				writeError(w, http.StatusBadRequest, fromNotCopy)
				return event.Event{}, false
			case ws.Closed != nil:
				writeError(w, http.StatusConflict, fromClosed)
				return event.Event{}, false
			case body.Machine != "" && body.Machine != a.machineOf(ws):
				writeError(w, http.StatusBadRequest, fromMachine)
				return event.Event{}, false
			case body.Mode != "" && body.Mode != ws.Mode:
				writeError(w, http.StatusBadRequest, fromMode)
				return event.Event{}, false
			}
			sb := true
			e := event.Event{ID: "wc_" + id, Kind: event.WorkspaceCreated, Time: a.cfg.Now().UTC(),
				Workspace: id, Machine: ws.Machine, Sandbox: &sb, Mode: ws.Mode, Origin: maker}
			switch {
			case now && !ws.Sandbox:
				// A folder used as it is has no copy to record: the new
				// workspace works in the same folders as they are.
				sb = false
			case now:
				cp, ok := a.checkpointNow(w, r, c.Turn)
				if !ok {
					return event.Event{}, false
				}
				e.MadeFrom = &event.WorkspaceFrom{Workspace: ws.ID, Checkpoint: cp}
			default:
				e.MadeFrom = &event.WorkspaceFrom{Workspace: ws.ID, Checkpoint: f.Checkpoint}
			}
			if len(ws.Folders) > 1 {
				for _, wf := range ws.Folders {
					e.Folders = append(e.Folders, event.WorkspaceFolderEntry{Name: string(wf.Name), Folder: wf.Folder, FolderRef: wf.FolderRef})
				}
			} else {
				e.Folder, e.FolderRef = ws.Folder, ws.FolderRef
			}
			return e, true
		},
		func(wsID string) {
			out, ok, err := a.cfg.Store.Workspace(ids.WorkspaceID(wsID))
			if err != nil || !ok {
				a.internal(w)
				return
			}
			writeJSON(w, http.StatusCreated, out)
		})
}

// checkpointNow asks the runner of the caller's running turn to record its
// copy now (queue/checkpoints.go) and waits for the answer, up to the turn
// wait. It answers the checkpoint, or false once it has written why not.
func (a *API) checkpointNow(w http.ResponseWriter, r *http.Request, turn string) (string, bool) {
	ask, err := a.cfg.Queue.AskCheckpoint(queue.DefaultTeam, turn)
	switch {
	case writeRevoked(w, err):
		return "", false
	case errors.Is(err, queue.ErrTurnNotRunning):
		writeError(w, http.StatusConflict, fromNowStopped)
		return "", false
	case err != nil:
		a.internal(w)
		return "", false
	}
	wait := a.cfg.TurnWait
	if wait == 0 {
		wait = DefaultTurnWait
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		done, cp, why, err := a.cfg.Queue.CheckpointAnswer(queue.DefaultTeam, ask)
		switch {
		case err != nil:
			a.internal(w)
			return "", false
		case done && why != "":
			if a.revoked(r) {
				writeError(w, http.StatusUnauthorized, "a valid bearer token is required")
				return "", false
			}
			if why == queue.ErrTurnNotRunning.Error() {
				why = fromNowStopped
			}
			writeError(w, http.StatusConflict, why)
			return "", false
		case done:
			return cp, true
		}
		select {
		case <-r.Context().Done():
			if a.revoked(r) {
				writeError(w, http.StatusUnauthorized, "a valid bearer token is required")
			}
			return "", false
		case <-deadline.C:
			if ref := callerRef(r); a.cfg.Keys != nil && ref != "" {
				if err := a.cfg.Keys.Live(queue.DefaultTeam, ref); writeRevoked(w, err) {
					return "", false
				} else if err != nil {
					a.internal(w)
					return "", false
				}
			}
			writeError(w, http.StatusGatewayTimeout, fromNowSlow)
			return "", false
		case <-tick.C:
		}
	}
}

// forkNotApplied: an apply or an update of a workspace made from another's
// copy. Its copy started from that copy's checkpoint, not from the folders,
// so its changes have no base in them to apply against or merge with.
const forkNotApplied = "this workspace is made from another workspace's copy: its changes stay in the record and are not applied to the folders, and the folders are not merged into it"
