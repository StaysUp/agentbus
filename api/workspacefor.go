package api

// Two fields of POST /api/v0/workspaces that make a workspace for an agent,
// which start_agent's first step sends (apps.go, startAgentApp):
//
//   - folders_of: the same folders as another workspace (the caller's own
//     by default). The person's folders, by their references, never that
//     workspace's copy: a Copy turn's "folder" is the folder its copy came
//     from. It only fills in folder_ref (or folders) and machine, so what
//     the caller may make is decided as for any workspace
//     (workspaceAuthority): a Copy turn names only folders its own
//     workspace holds, which these are.
//   - agent: the saved agent the workspace is for. Its mode is the default,
//     narrowed to the caller's policy (policy.Within); a mode sent with it
//     may only narrow the agent's.

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
)

// Refusals of folders_of and agent. Fixed wording.
const (
	agentWithSandboxOrFrom = "send agent with mode, or none for the agent's own; not with sandbox or from"
	foldersOfWithOthers    = "send folders_of, or folder, folder_ref, folders or from, not both"
	foldersOfNoOwn         = "folders_of needs workspace: only an agent's turn token may leave it out, for its own workspace"
	foldersOfBad           = "folders_of.workspace must be a workspace id (ws_ and 16 hex digits)"
	foldersOfOutside       = "a turn token makes a workspace only of the folders of a workspace in its authority"
	foldersOfMissing       = "folders_of names no workspace"
	foldersOfEmpty         = "folders_of names a workspace with no folder"
	foldersOfMachine       = "machine must be the machine of the workspace named in folders_of, or left out"
)

// foldersOf fills body's folders and machine from the workspace its
// folders_of names, and has answered why not when it returns false.
func (a *API) foldersOf(w http.ResponseWriter, r *http.Request, body *WorkspaceRequest) bool {
	if body.Folder != "" || body.FolderRef != "" || len(body.Folders) > 0 || body.From != nil {
		writeError(w, http.StatusBadRequest, foldersOfWithOthers)
		return false
	}
	c := callerOf(r)
	src := ids.WorkspaceID(body.FoldersOf.Workspace)
	switch {
	case src == "" && (c.Turn == "" || c.Session == ""):
		writeError(w, http.StatusBadRequest, foldersOfNoOwn)
		return false
	case src == "":
		own, found, err := a.workspaceOf(c.Session)
		if err != nil {
			a.internal(w)
			return false
		}
		if !found {
			writeError(w, http.StatusForbidden, agentNoWorkspace)
			return false
		}
		src = own
	case !sessionID.MatchString(string(src)):
		writeError(w, http.StatusBadRequest, foldersOfBad)
		return false
	}
	may, err := c.May(run.ActRead, run.InWorkspace(src))
	if err != nil {
		a.internal(w)
		return false
	}
	if !may {
		writeError(w, http.StatusForbidden, foldersOfOutside)
		return false
	}
	ws, found, err := a.cfg.Store.Workspace(src)
	if err != nil {
		a.internal(w)
		return false
	}
	if !found {
		writeError(w, http.StatusNotFound, foldersOfMissing)
		return false
	}
	if body.Machine != "" && body.Machine != a.machineOf(ws) {
		writeError(w, http.StatusBadRequest, foldersOfMachine)
		return false
	}
	body.Machine = a.machineOf(ws)
	switch {
	case len(ws.Folders) > 1:
		for _, f := range ws.Folders {
			if f.FolderRef != "" {
				body.Folders = append(body.Folders, WorkspaceFolderRequest{FolderRef: f.FolderRef})
			} else {
				body.Folders = append(body.Folders, WorkspaceFolderRequest{Folder: f.Folder})
			}
		}
	case ws.FolderRef != "":
		body.FolderRef = ws.FolderRef
	case ws.Folder != "":
		body.Folder = ws.Folder
	default:
		writeError(w, http.StatusBadRequest, foldersOfEmpty)
		return false
	}
	body.FoldersOf = nil
	return true
}

// agentMode sets body's mode from its agent's, narrowed to the caller's
// policy, when body names no mode; with one, it checks the mode gives the
// agent no more room than its own. It has answered why not when it
// returns false.
func (a *API) agentMode(w http.ResponseWriter, r *http.Request, body *WorkspaceRequest) bool {
	ag, err := a.resolveAgent(body.Agent)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return false
	}
	mode := ag.Mode
	if mode == "" {
		mode = agents.DefaultMode
	}
	if !policy.Of(mode).Known() {
		writeError(w, http.StatusConflict, "agent "+strconv.Quote(string(body.Agent))+" has a mode AgentBus does not know; set its mode to direct, copy or sandbox")
		return false
	}
	if body.Mode != "" || body.Sandbox != nil {
		// A mode sent may only narrow the agent's.
		if !policy.Of(body.mode()).Within(policy.Of(mode)) {
			writeError(w, http.StatusConflict, "mode "+body.mode()+" gives agent "+strconv.Quote(string(body.Agent))+
				" more room than its own mode, "+mode+"; send a narrower mode, or leave mode out for the agent's own")
			return false
		}
		return true
	}
	// The agent's own mode, narrowed to the caller's: a turn never makes a
	// workspace wider than its own policy (workspaceAuthority checks it
	// again, as for any workspace).
	if c := callerOf(r); c.Turn != "" && !policy.Of(mode).Within(c.Policy) {
		mode = c.Policy.Mode
	}
	body.Mode = mode
	if msg := body.checkMode(); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return false
	}
	return true
}

// agentKeyFirst hashes a request that names an agent as sent (sentHash)
// and answers a keyed one from what its key made, before the agent is read:
// its mode can change between a request and its retry, and fills in the
// mode, the folders' checks and the workspace to make. Every path that makes
// the workspace records sentHash, the folder check that makes one too, so
// the key has one identity wherever it is held: the record, or a folder
// check still running (queue.FolderRequest.Hash). The agent field is new
// with start_agent, so no key made before holds another hash. It has
// answered when it returns true.
func (a *API) agentKeyFirst(w http.ResponseWriter, r *http.Request, body *WorkspaceRequest) bool {
	// One folder, sent in folders or alone, hashes the same. The mode is
	// kept as sent: with none, it is the agent's, read only after the key.
	asked := *body
	if len(asked.Folders) == 1 && asked.Folder == "" && asked.FolderRef == "" {
		asked.Folder, asked.FolderRef, asked.Folders = asked.Folders[0].Folder, asked.Folders[0].FolderRef, nil
	}
	sent, err := json.Marshal(asked)
	if err != nil {
		a.internal(w)
		return true
	}
	body.sentHash = requestHash(withMaker([]string{"agent request", string(sent)}, callerOf(r).origin())...)
	key := body.IdempotencyKey
	if key == "" {
		return false
	}
	if a.workspaceByKey(w, callerOf(r), key, body.sentHash) {
		return true
	}
	if a.cfg.Queue == nil {
		return false
	}
	// A key whose folder check is still running gets that check; a check of
	// another request, or one that makes no workspace, is a conflict.
	job, err := a.cfg.Queue.ByKey(queue.DefaultTeam, queue.FolderKeyPrefix+key)
	switch {
	case errors.Is(err, queue.ErrNotFound):
		return false
	case err != nil:
		a.internal(w)
		return true
	}
	if len(job.Spec.MakeWorkspace) == 0 || job.Spec.MakeHash != body.sentHash {
		writeError(w, http.StatusConflict, workspaceConflict)
		return true
	}
	a.answerCheck(w, callerOf(r), job, key)
	return true
}

// hashOr is the request's hash: sentHash for a request that names an agent
// (agentKeyFirst), else computed, over its fields as resolved, as before.
func (b WorkspaceRequest) hashOr(computed string) string {
	if b.sentHash != "" {
		return b.sentHash
	}
	return computed
}
