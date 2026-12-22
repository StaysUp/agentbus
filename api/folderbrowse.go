package api

// The folder kinds of machine action (machineactions.go): folder.check
// checks and registers a typed folder, folder.list lists the folders inside
// one folder, and folder.make makes a new one inside one. Control never
// reads a folder: each is a folder job to the machine's runner
// (queue.KindFolder, Spec.FolderOp). The path asked rides the job in memory
// only (queue.RegisterFolder), and what the runner answers to a list or a
// make is held in memory only, for queue.FolderKeep (queue.FolderShown):
// neither is written on control's disk.
//
// Making a folder makes a folder, nothing more: it registers nothing and
// starts no session. The caller then types the new folder into the routes
// that take a typed folder, as any other.

import (
	"strings"

	"github.com/staysup/agentbus/queue"
)

// FolderCheckInput is folder.check's input.
type FolderCheckInput struct {
	Folder string `json:"folder" doc:"An absolute path, or one starting with ~/ for the home of the user the machine's runner runs as, to a directory on the machine. Typing it is the grant: that machine's runner checks and registers it."`
}

// FolderCheckResult is folder.check's result.
type FolderCheckResult struct {
	FolderRef string   `json:"folder_ref,omitempty" doc:"For one typed folder: its reference, to name as folder_ref with machine."`
	Refs      []string `json:"folder_refs,omitempty" doc:"For several typed folders (a workspace's): each one's reference, in the order they were typed."`
	Workspace string   `json:"workspace,omitempty" doc:"When the check came from POST /api/v0/workspaces: the workspace it makes once every folder is registered, named from the start. GET /api/v0/workspaces/{id} answers 404 until then, naming this check, and stays 404 when the check is refused, saying why."`
}

// FolderListInput is folder.list's input.
type FolderListInput struct {
	Path string `json:"path,omitempty" doc:"The folder to list: an absolute path, or one starting with ~/ for the home of the user the machine's runner runs as. Absent or empty: that home."`
}

// FolderListResult is folder.list's result.
type FolderListResult struct {
	Path    string   `json:"path" doc:"The folder listed, as a cleaned absolute path on its machine (~ expanded)."`
	Parent  string   `json:"parent,omitempty" doc:"The folder above path, to list to go up. Absent at the root."`
	Home    string   `json:"home" doc:"The home of the user the machine's runner runs as."`
	Folders []string `json:"folders" doc:"The names of the folders inside path, sorted, hidden ones (a name starting with .) included, and a link that leads to a folder listed as one. Names only: no file is listed or read. Empty when it holds none."`
	More    bool     `json:"more,omitempty" doc:"path holds more folders than one answer carries (5000 names, or 1 MiB of them), and folders has the first by name."`
}

// FolderMakeInput is folder.make's input.
type FolderMakeInput struct {
	Path string `json:"path" doc:"The folder to make the new one in: an absolute path, or one starting with ~/ for the home of the user the machine's runner runs as. It must be there."`
	Name string `json:"name" doc:"The new folder's name: 1 to 255 bytes, not . or .., with no / in it."`
}

// FolderMakeResult is folder.make's result.
type FolderMakeResult struct {
	Path string `json:"path" doc:"The new folder's absolute path, to type as folder in the routes that take one."`
}

// Fixed wording of the folder kinds.
const (
	badListPath = "path must be empty, an absolute path, or start with ~/, at most 4096 bytes"
	badMakeName = "name must be 1 to 255 bytes, not . or .., with no / in it"
	browseGone  = "the machine's answer is no longer held; list the folder again to see what it holds"
)

// newFolderName is whether name may name a new folder (folders.CheckName,
// which control cannot import).
func newFolderName(name string) bool {
	return name != "" && name != "." && name != ".." && len(name) <= 255 && !strings.ContainsAny(name, "/\x00")
}

// folderCheckOutcome is what ended folder check j answers: the references
// it registered, or why it registered none.
func folderCheckOutcome(j queue.Job) (FolderCheckResult, string) {
	if why := jobRefused(j); why != "" {
		return FolderCheckResult{}, why
	}
	res, _ := queue.ReadResult(j.Result)
	if res.FolderRef == "" && len(res.FolderRefs) == 0 {
		return FolderCheckResult{}, checkFailed
	}
	out := FolderCheckResult{FolderRef: res.FolderRef, Refs: res.FolderRefs}
	if len(j.Spec.MakeWorkspace) > 0 {
		out.Workspace = queue.WorkspaceOfJob(j.ID)
	}
	return out, ""
}

// folderListOutcome is what ended folder list j answers, while control
// holds it.
func (a *API) folderListOutcome(j queue.Job) (any, string) {
	if why := jobRefused(j); why != "" {
		return nil, why
	}
	listing, _, ok := a.cfg.Queue.FolderShown(j.ID)
	switch {
	case !ok:
		return nil, browseGone
	case listing == nil:
		return nil, checkFailed
	}
	names := listing.Folders
	if names == nil {
		names = []string{}
	}
	return FolderListResult{Path: listing.Path, Parent: listing.Parent, Home: listing.Home, Folders: names, More: listing.More}, ""
}

// folderMakeOutcome is what ended folder make j answers, while control
// holds it.
func (a *API) folderMakeOutcome(j queue.Job) (any, string) {
	if why := jobRefused(j); why != "" {
		return nil, why
	}
	_, made, ok := a.cfg.Queue.FolderShown(j.ID)
	switch {
	case !ok:
		return nil, browseGone
	case made == "":
		return nil, checkFailed
	}
	return FolderMakeResult{Path: made}, ""
}
