package api

// Browsing a machine's folders, to pick a session's folder: POST
// /api/v0/folder-lists lists the folders inside one folder, and POST
// /api/v0/folder-makes makes a new one inside one. Control never reads a
// folder: each is a folder job to the machine's runner (queue.KindFolder,
// Spec.FolderOp), answered 202 at once, whose outcome GET
// /api/v0/folder-checks/{id} reads, as a typed folder's check is. The path
// asked rides the job in memory only (queue.RegisterFolder), and what the
// runner answers is held in memory only, for queue.FolderKeep
// (queue.FolderShown): neither is written on control's disk.
//
// Making a folder makes a folder, nothing more: it registers nothing and
// starts no session. The caller then types the new folder into the routes
// that take a typed folder, as any other.

import (
	"net/http"
	"strings"

	"github.com/staysup/agentbus/queue"
)

// FolderListRequest is the body of POST /api/v0/folder-lists.
type FolderListRequest struct {
	Machine string `json:"machine,omitempty" doc:"The machine whose folders to list (con_ and 16 hex digits), from GET /api/v0/runners. Absent: the only machine online, as for a typed folder."`
	Path    string `json:"path,omitempty" doc:"The folder to list: an absolute path, or one starting with ~/ for the home of the user the machine's runner runs as. Absent or empty: that home."`
}

// FolderMakeRequest is the body of POST /api/v0/folder-makes.
type FolderMakeRequest struct {
	Machine        string `json:"machine,omitempty" doc:"The machine to make the folder on (con_ and 16 hex digits), from GET /api/v0/runners. Absent: the only machine online, as for a typed folder."`
	Path           string `json:"path" doc:"The folder to make the new one in: an absolute path, or one starting with ~/ for the home of the user the machine's runner runs as. It must be there."`
	Name           string `json:"name" doc:"The new folder's name: 1 to 255 bytes, not . or .., with no / in it."`
	IdempotencyKey string `json:"idempotency_key,omitempty" doc:"Optional, 1 to 128 characters of A-Z, a-z, 0-9 and . _ : -. A retry with the same key answers the same check and makes nothing new."`
}

// Fixed wording of the browse routes.
const (
	badList     = "the body must be one JSON object with optionally machine and path"
	badMake     = "the body must be one JSON object with path and name, and optionally machine and idempotency_key"
	badListPath = "path must be empty, an absolute path, or start with ~/, at most 4096 bytes"
	badMakeName = "name must be 1 to 255 bytes, not . or .., with no / in it"
	browseGone  = "the machine's answer is no longer held; list the folder again to see what it holds"
)

// newFolderName is whether name may name a new folder (folders.CheckName,
// which control cannot import).
func newFolderName(name string) bool {
	return name != "" && name != "." && name != ".." && len(name) <= 255 && !strings.ContainsAny(name, "/\x00")
}

// listFolderContents serves POST /api/v0/folder-lists.
func (a *API) listFolderContents(w http.ResponseWriter, r *http.Request) {
	var body FolderListRequest
	if !decodeObject(r, &body) {
		writeError(w, http.StatusBadRequest, badList)
		return
	}
	if body.Path != "" && !typedFolderShape(body.Path) {
		writeError(w, http.StatusBadRequest, badListPath)
		return
	}
	path := body.Path
	if path == "" {
		path = "~" // the runner's home, expanded on its machine
	}
	a.browse(w, r, body.Machine, queue.FolderRequest{Op: queue.FolderList, Paths: []string{path}})
}

// makeFolder serves POST /api/v0/folder-makes.
func (a *API) makeFolder(w http.ResponseWriter, r *http.Request) {
	var body FolderMakeRequest
	if !decodeObject(r, &body) || body.Path == "" {
		writeError(w, http.StatusBadRequest, badMake)
		return
	}
	if !typedFolderShape(body.Path) {
		writeError(w, http.StatusBadRequest, badFolder)
		return
	}
	if !newFolderName(body.Name) {
		writeError(w, http.StatusBadRequest, badMakeName)
		return
	}
	if msg := checkIdempotencyKey(body.IdempotencyKey); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	a.browse(w, r, body.Machine, queue.FolderRequest{Op: queue.FolderMake, Paths: []string{body.Path, body.Name}, Key: body.IdempotencyKey})
}

// browse queues folder job req on machine (the only one online, when
// empty) and answers 202 with its check, held to the same reach as a typed
// folder: a turn token only where its reach is the whole machine.
func (a *API) browse(w http.ResponseWriter, r *http.Request, machine string, req queue.FolderRequest) {
	if a.cfg.Queue == nil {
		writeError(w, http.StatusNotFound, noTurns)
		return
	}
	machine, status, msg := a.typedMachine(machine)
	if msg != "" {
		a.typedRefused(w, status, msg)
		return
	}
	if reach, err := callerOf(r).limits.machines(a); err != nil {
		a.internal(w)
		return
	} else if !reach.home(machine) {
		writeError(w, http.StatusForbidden, agentPathRefused)
		return
	}
	req.Machine = machine
	job, ok := a.checkFolders(w, callerOf(r), req)
	if !ok {
		return
	}
	writeJSON(w, http.StatusAccepted, a.anyCheckOf(job))
}

// anyCheckOf is folder job j as the API shows it: a typed folder's check
// (checkOf), or a list's or make's, with what its runner answered.
func (a *API) anyCheckOf(j queue.Job) FolderCheck {
	if j.Spec.FolderOp == "" {
		return checkOf(j)
	}
	c := FolderCheck{Job: j.ID, Machine: j.Spec.Machine, State: CheckChecking}
	if j.Ended == nil {
		return c
	}
	res, _ := queue.ReadResult(j.Result)
	switch {
	case res.Refused != "":
		c.State, c.Refused = CheckRefused, res.Refused
		return c
	case j.State == queue.Cancelled:
		c.State, c.Refused = CheckRefused, checkSlow
		return c
	case j.State != queue.Finished:
		c.State, c.Refused = CheckRefused, checkFailed
		return c
	}
	listing, made, ok := a.cfg.Queue.FolderShown(j.ID)
	switch {
	case !ok:
		c.State, c.Refused = CheckRefused, browseGone
	case j.Spec.FolderOp == queue.FolderList && listing != nil:
		names := listing.Folders
		if names == nil {
			names = []string{}
		}
		c.State, c.Path, c.Parent, c.Home, c.Folders, c.More = CheckListed, listing.Path, listing.Parent, listing.Home, &names, listing.More
	case j.Spec.FolderOp == queue.FolderMake && made != "":
		c.State, c.Path = CheckMade, made
	default:
		c.State, c.Refused = CheckRefused, checkFailed
	}
	return c
}
