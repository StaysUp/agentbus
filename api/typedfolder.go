package api

// A folder a person typed, on the machine they chose. Control never reads a
// folder, and keeps no list of folders: the machine's runner owns them
// (folders.json stays on that machine), and control knows them from its
// report (GET /api/v0/folders). So a typed path becomes a folder job to
// that machine (queue.KindFolder), in agentbus up as in agentbus server, and
// the request answers 202 at once with the job, which nobody waits on
// inside the request. Its runner expands ~, checks the folder, registers it
// and reports it; the job's result carries the reference, or the plain
// reason it was refused (GET /api/v0/folder-checks/{id}). A workspace asked
// for on a typed path is made by control's finisher when the job succeeds,
// as one queued step after it (jobs.keepOutcomes).

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
)

// FolderCheck is a folder job: the check of typed folders on their machine.
type FolderCheck struct {
	Job       string    `json:"job" doc:"The folder check's id (job_ and 16 hex digits). Read it at GET /api/v0/folder-checks/{id}."`
	Machine   string    `json:"machine" doc:"The machine whose runner checks the folders (con_ and 16 hex digits)."`
	State     string    `json:"state" doc:"checking: the machine's runner has not answered yet. registered: every folder is registered, and folder_ref (or folder_refs) names it. listed (a check from POST /api/v0/folder-lists): path, parent, home and folders say what the folder holds. made (a check from POST /api/v0/folder-makes): path is the new folder. refused: refused says why. A typed folder refused registered nothing. A listing or make whose answer control no longer holds reads refused too, and that make may have made its folder: list the folder to see."`
	FolderRef string    `json:"folder_ref,omitempty" doc:"With state registered, for one typed folder: its reference, to name as folder_ref with machine."`
	Refs      []string  `json:"folder_refs,omitempty" doc:"With state registered, for several typed folders: each one's reference, in the order they were typed."`
	Workspace string    `json:"workspace,omitempty" doc:"When the check came from POST /api/v0/workspaces: the workspace it makes once every folder is registered. GET /api/v0/workspaces/{id} answers 404 until then, and stays 404 when the check is refused."`
	Refused   string    `json:"refused,omitempty" doc:"With state refused: why, in one sentence that names no path."`
	Path      string    `json:"path,omitempty" doc:"With state listed: the folder listed, as a cleaned absolute path on its machine (~ expanded). With state made: the new folder's absolute path, to type as folder in the routes that take one."`
	Parent    string    `json:"parent,omitempty" doc:"With state listed: the folder above path, to list to go up. Absent at the root."`
	Home      string    `json:"home,omitempty" doc:"With state listed: the home of the user the machine's runner runs as."`
	Folders   *[]string `json:"folders,omitempty" doc:"With state listed: the names of the folders inside path, sorted, hidden ones (a name starting with .) included, and a link that leads to a folder listed as one. Names only: no file is listed or read. Empty when it holds none."`
	More      bool      `json:"more,omitempty" doc:"With state listed: path holds more folders than one answer carries (5000 names, or 1 MiB of them), and folders has the first by name."`
}

// Folder check states (FolderCheck.State).
const (
	CheckChecking   = "checking"
	CheckRegistered = "registered"
	CheckListed     = "listed"
	CheckMade       = "made"
	CheckRefused    = "refused"
)

// FolderRegisterRequest is the body of POST /api/v0/folders.
type FolderRegisterRequest struct {
	Folder         string `json:"folder" doc:"An absolute path, or one starting with ~/ for the home of the user the machine's runner runs as, to a directory on the machine named by machine. Typing it is the grant: that machine's runner checks and registers it."`
	Machine        string `json:"machine,omitempty" doc:"The machine that holds the folder (con_ and 16 hex digits), from GET /api/v0/runners. Absent: the only machine online."`
	IdempotencyKey string `json:"idempotency_key,omitempty" doc:"Optional, 1 to 128 characters of A-Z, a-z, 0-9 and . _ : -. A retry with the same key answers the same check and queues nothing new."`
}

// Fixed wording of a folder check that did not get its answer.
const (
	checkSlow   = "the machine's runner did not take the folder check within 15 seconds; check that it runs, and send it again"
	checkFailed = "the machine's runner could not check the folder; send it again"
	checkKey    = "idempotency_key already checked other folders, or on another machine; send a new key"
)

// typedMachine is the machine whose runner checks a typed folder: the one
// named, when it is online; else the only one online. status and msg say why
// not, when msg is not empty. The same rule in agentbus up and server:
// control has no machine of its own.
func (a *API) typedMachine(machine string) (string, int, string) {
	if machine != "" {
		if !queue.ConnectorShape.MatchString(machine) {
			return "", http.StatusBadRequest, "machine must be con_ and 16 hex digits: a machine's id, from GET /api/v0/runners"
		}
		seen, err := a.cfg.Queue.MachineSeen(queue.DefaultTeam, machine)
		if err != nil {
			return "", http.StatusInternalServerError, "internal"
		}
		if !seen {
			return "", http.StatusServiceUnavailable, "machine " + machine + " is offline; start agentbus runner there, or name another"
		}
		return machine, 0, ""
	}
	all, err := a.cfg.Queue.Machines(queue.DefaultTeam)
	if err != nil {
		return "", http.StatusInternalServerError, "internal"
	}
	switch len(all) {
	case 0:
		return "", http.StatusServiceUnavailable, "no machine is online, so the folder cannot be reached; start agentbus runner on the folder's machine"
	case 1:
		return all[0].ID, 0, ""
	}
	return "", http.StatusBadRequest, severalOnline(all)
}

// severalOnline is the refusal of a typed folder with no machine while more
// than one is online: it names each, so the person can pick one.
func severalOnline(all []queue.OnlineMachine) string {
	names := make([]string, len(all))
	for i, m := range all {
		names[i] = m.Name + " (" + m.ID + ")"
	}
	return strconv.Itoa(len(all)) + " machines are online: " + strings.Join(names, ", ") +
		"; pass machine to say which one holds the folder"
}

// checkFolders queues the folder job of req and answers it, having written
// the refusal when ok is false. A retry under the same key gets the job the
// key first made.
func (a *API) checkFolders(w http.ResponseWriter, c *caller, req queue.FolderRequest) (queue.Job, bool) {
	req.MadeBy = c.KeyID
	if c.Turn != "" {
		req.MadeBy = c.Turn
	}
	job, _, err := a.cfg.Queue.RegisterFolder(queue.DefaultTeam, req)
	switch {
	case errors.Is(err, queue.ErrFull):
		writeError(w, http.StatusTooManyRequests, "too many jobs are waiting; wait for some to end and retry")
		return job, false
	case errors.Is(err, queue.ErrKeyConflict):
		writeError(w, http.StatusConflict, checkKey)
		return job, false
	case err != nil:
		a.internal(w)
		return job, false
	}
	// A retry must reach the original check too.
	if !a.mayFolderCheck(c, job) {
		writeError(w, http.StatusForbidden, c.limits.refusal())
		return job, false
	}
	// Read back: a retry's job may have ended already.
	if job, err = a.cfg.Queue.Get(queue.DefaultTeam, job.ID); err != nil {
		a.internal(w)
		return job, false
	}
	return job, true
}

// checkOf is folder job j as the API shows it.
func checkOf(j queue.Job) FolderCheck {
	c := FolderCheck{Job: j.ID, Machine: j.Spec.Machine, State: CheckChecking}
	if len(j.Spec.MakeWorkspace) > 0 {
		c.Workspace = queue.WorkspaceOfJob(j.ID)
	}
	if j.Ended == nil {
		return c
	}
	res, _ := queue.ReadResult(j.Result)
	switch {
	case res.Refused != "":
		c.State, c.Refused = CheckRefused, res.Refused
	case j.State == queue.Finished && (res.FolderRef != "" || len(res.FolderRefs) > 0):
		c.State, c.FolderRef, c.Refs = CheckRegistered, res.FolderRef, res.FolderRefs
	case j.State == queue.Cancelled:
		c.State, c.Refused = CheckRefused, checkSlow
	default:
		c.State, c.Refused = CheckRefused, checkFailed
	}
	return c
}

// registerFolder serves POST /api/v0/folders: a typed folder becomes a
// folder job to its machine, answered 202 at once.
func (a *API) registerFolder(w http.ResponseWriter, r *http.Request) {
	var body FolderRegisterRequest
	if !decodeObject(r, &body) || body.Folder == "" {
		writeError(w, http.StatusBadRequest, "the body must be one JSON object with folder, and optionally machine and idempotency_key")
		return
	}
	if !typedFolderShape(body.Folder) {
		writeError(w, http.StatusBadRequest, badFolder)
		return
	}
	if msg := checkIdempotencyKey(body.IdempotencyKey); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if a.cfg.Queue == nil {
		writeError(w, http.StatusNotFound, noTurns)
		return
	}
	machine, status, msg := a.typedMachine(body.Machine)
	if msg != "" {
		a.typedRefused(w, status, msg)
		return
	}
	// A turn token types a folder only where its reach is the whole machine:
	// a Direct session's own (O2.3). A walled agent never probes the disk.
	if reach, err := callerOf(r).limits.machines(a); err != nil {
		a.internal(w)
		return
	} else if !reach.registers(machine) {
		writeError(w, http.StatusForbidden, agentPathRefused)
		return
	}
	job, ok := a.checkFolders(w, callerOf(r), queue.FolderRequest{Machine: machine, Paths: []string{body.Folder}, Key: body.IdempotencyKey})
	if !ok {
		return
	}
	writeJSON(w, http.StatusAccepted, checkOf(job))
}

// typedRefused writes a typed folder's refusal, as typedMachine said it.
func (a *API) typedRefused(w http.ResponseWriter, status int, msg string) {
	if status == http.StatusInternalServerError {
		a.internal(w)
		return
	}
	writeError(w, status, msg)
}

// folderCheck serves GET /api/v0/folder-checks/{id}.
func (a *API) folderCheck(w http.ResponseWriter, r *http.Request, id string) {
	if !noBody(w, r) {
		return
	}
	if a.cfg.Queue == nil || !strings.HasPrefix(id, "job_") {
		writeError(w, http.StatusNotFound, "no such folder check")
		return
	}
	j, err := a.cfg.Queue.Get(queue.DefaultTeam, id)
	switch {
	case errors.Is(err, queue.ErrNotFound):
		writeError(w, http.StatusNotFound, "no such folder check")
		return
	case err != nil:
		a.internal(w)
		return
	case j.Kind != queue.KindFolder:
		writeError(w, http.StatusNotFound, "no such folder check")
		return
	}
	if !a.mayFolderCheck(callerOf(r), j) {
		writeError(w, http.StatusNotFound, "no such folder check")
		return
	}
	writeJSON(w, http.StatusOK, a.anyCheckOf(j))
}

// typedWorkspace answers POST /api/v0/workspaces for a body that types one
// or more folders: their check is queued with the workspace.created to
// write once it succeeds (made, with each typed folder's reference empty,
// in the order of paths), and the request answers 202 with the check. A
// retry with the same key gets the workspace once it is made, or the
// check's refusal.
//
// sentHash, set for a request that names an agent (agentKeyFirst), is what
// the check's key is matched by in place of the workspace it makes; a
// request with no agent is matched by that workspace, as before.
func (a *API) typedWorkspace(w http.ResponseWriter, c *caller, machine string, paths []string, key, hash, sentHash string, made event.Event) {
	if done := a.workspaceByKey(w, c, key, hash); done {
		return
	}
	machine, status, msg := a.typedMachine(machine)
	if msg != "" {
		a.typedRefused(w, status, msg)
		return
	}
	made.KeyID, made.KeyName = c.KeyID, c.KeyName
	made.IdempotencyKey, made.RequestHash = key, hash
	mb, err := json.Marshal(made)
	if err != nil {
		a.internal(w)
		return
	}
	job, ok := a.checkFolders(w, c, queue.FolderRequest{Machine: machine, Paths: paths, Key: key, Make: mb, Hash: sentHash})
	if !ok {
		return
	}
	a.answerCheck(w, c, job, key)
}

// answerCheck answers POST /api/v0/workspaces with the folder check job
// that makes its workspace: the workspace once made, the check's refusal,
// or the check while it runs.
func (a *API) answerCheck(w http.ResponseWriter, who *caller, job queue.Job, key string) {
	if !a.mayAt(w, who, run.ActWorkspaceCreate, run.InWorkspace(ids.WorkspaceID(queue.WorkspaceOfJob(job.ID)))) {
		return
	}
	c := checkOf(job)
	switch {
	case c.State == CheckRefused && key != "":
		// The key's check ended refused: a retry gets the same answer.
		writeError(w, http.StatusBadRequest, c.Refused)
	case c.State == CheckRegistered && key != "":
		// Made by the finisher since the record was read above.
		a.replyWorkspace(w, who, c.Workspace)
	default:
		writeJSON(w, http.StatusAccepted, c)
	}
}

// replyWorkspace writes the workspace id as POST /api/v0/workspaces answers
// it: 201 with the workspace.
func (a *API) replyWorkspace(w http.ResponseWriter, c *caller, id string) {
	if !a.mayAt(w, c, run.ActRead, run.InWorkspace(ids.WorkspaceID(id))) {
		return
	}
	out, ok, err := a.cfg.Store.Workspace(ids.WorkspaceID(id))
	if err != nil || !ok {
		a.internal(w)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

// mayFolderCheck lets a key read only checks it registered. A narrow key
// has no machine-wide read, and a listing/make never becomes a typed check.
func (a *API) mayFolderCheck(c *caller, j queue.Job) bool {
	if c.KeyID != "" && policy.LimitsOf(c.Policy).OwnOnly {
		return j.Spec.FolderOp == "" && j.Links.MadeBy == c.KeyID
	}
	reach, err := c.limits.machines(a)
	return err == nil && reach.home(j.Spec.Machine)
}
