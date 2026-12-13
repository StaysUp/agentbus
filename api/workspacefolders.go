package api

// POST /api/v0/workspaces with folders: a workspace with several folders, all
// on one machine. Its copy holds each folder side by side under one top, named
// by the folder's last path part, and the names are stored on the
// workspace.created, never computed again.

import (
	"net/http"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/workspace"
)

// createMultiWorkspace serves POST /api/v0/workspaces for a body with two or
// more folders.
func (a *API) createMultiWorkspace(w http.ResponseWriter, r *http.Request, body WorkspaceRequest, maker *event.Origin) {
	if a.cfg.Queue == nil {
		writeError(w, http.StatusNotFound, noTurns)
		return
	}
	if len(body.Folders) > MaxWorkspaceFolders {
		writeError(w, http.StatusBadRequest, "a workspace holds at most "+strconv.Itoa(MaxWorkspaceFolders)+" folders")
		return
	}
	// Direct works in the person's folders as they are, with no copy and no
	// wall, so several folders add nothing there (his call, 2026-11-23).
	if body.Sandbox != nil && !*body.Sandbox {
		writeError(w, http.StatusBadRequest, "a workspace with several folders needs mode copy or sandbox; a direct workspace has one folder")
		return
	}
	if body.Machine != "" && !queue.ConnectorShape.MatchString(body.Machine) {
		writeError(w, http.StatusBadRequest, "machine must be "+queue.ConnectorShape.String())
		return
	}
	parts := withMode([]string{body.Machine, "true"}, body)
	for _, f := range body.Folders {
		if (f.Folder == "") == (f.FolderRef == "") {
			writeError(w, http.StatusBadRequest, "each of folders needs folder or folder_ref, not both and not neither")
			return
		}
		if f.FolderRef != "" && !queue.FolderRefShape.MatchString(f.FolderRef) {
			writeError(w, http.StatusBadRequest, "folder_ref must be "+queue.FolderRefShape.String())
			return
		}
		if f.Folder != "" && !typedFolderShape(f.Folder) {
			writeError(w, http.StatusBadRequest, badFolder)
			return
		}
		parts = append(parts, f.Folder, f.FolderRef)
	}
	c := callerOf(r)
	hash := body.hashOr(requestHash(withMaker(parts, maker)...))
	// A retry of a workspace already made gets it, whatever its machine's
	// runner does now.
	if done := a.workspaceByKey(w, c, body.IdempotencyKey, hash); done {
		return
	}
	folders, conn, typed, ok := a.resolveFolders(w, body)
	if !ok {
		return
	}
	sb := true
	made := event.Event{Machine: conn, Sandbox: &sb, Mode: body.eventMode(), Folders: folders, Origin: maker}
	if len(typed) > 0 {
		a.typedWorkspace(w, c, conn, typed, body.IdempotencyKey, hash, body.sentHash, made)
		return
	}
	id := queue.NewID("ws_")
	a.idempotentCreate(w, c, event.WorkspaceCreated, "$.workspace", body.IdempotencyKey, hash, workspaceConflict, id,
		func() (event.Event, bool) {
			made.ID, made.Kind, made.Time, made.Workspace = "wc_"+id, event.WorkspaceCreated, a.cfg.Now().UTC(), id
			return made, true
		},
		func(wsID string) { a.replyWorkspace(w, c, wsID) })
}

// workspaceByKey answers a retry of POST /api/v0/workspaces whose key already
// made a workspace: 201 with it, or 409 when the key made it of other
// fields. done is false when the key made none (or there is no key).
func (a *API) workspaceByKey(w http.ResponseWriter, c *caller, key, hash string) (done bool) {
	if key == "" {
		return false
	}
	id, hitHash, found, err := a.cfg.Store.CreatedByKey(event.WorkspaceCreated, "$.workspace", key)
	switch {
	case err != nil:
		a.internal(w)
		return true
	case !found:
		return false
	case hitHash != hash:
		writeError(w, http.StatusConflict, workspaceConflict)
		return true
	}
	a.replyWorkspace(w, c, id)
	return true
}

// resolveFolders names the body's folders, all on one machine, and answers
// that machine and the typed paths in order: each folder_ref must be one its
// machine's report lists; each typed folder keeps an empty reference, which
// its check fills in (typedWorkspace), and the last part of its path as its
// name. It writes the refusal and answers ok false when one cannot be used.
func (a *API) resolveFolders(w http.ResponseWriter, body WorkspaceRequest) (out []event.WorkspaceFolderEntry, conn string, typed []string, ok bool) {
	conn = body.Machine
	listed, err := a.cfg.Queue.Folders(queue.DefaultTeam)
	if err != nil {
		a.internal(w)
		return nil, "", nil, false
	}
	if conn == "" {
		// The machine of the first folder_ref fixes it; with typed folders
		// only, their check picks the only machine online.
		for _, f := range body.Folders {
			if f.FolderRef == "" {
				continue
			}
			var msg string
			if conn, msg = a.machineOfRef(f.FolderRef); msg == "internal" {
				a.internal(w)
				return nil, "", nil, false
			} else if msg != "" {
				writeError(w, http.StatusBadRequest, msg)
				return nil, "", nil, false
			}
			break
		}
	}
	if conn == "" {
		machine, status, msg := a.typedMachine("")
		if msg != "" {
			a.typedRefused(w, status, msg)
			return nil, "", nil, false
		}
		conn = machine
	}
	out = make([]event.WorkspaceFolderEntry, 0, len(body.Folders))
	seen := map[string]bool{}
	used := map[string]bool{}
	for _, f := range body.Folders {
		ref, name := f.FolderRef, ""
		if f.Folder != "" {
			typed = append(typed, f.Folder)
			name = lastPart(f.Folder)
		} else {
			found := false
			for _, l := range listed {
				if l.Ref == ref && l.Machine == conn {
					found, name = true, l.Name
					break
				}
			}
			if !found {
				writeError(w, http.StatusBadRequest, "folder_ref "+ref+" is not a folder of machine "+conn+"; all of a workspace's folders are on one machine")
				return nil, "", nil, false
			}
			if seen[ref] {
				writeError(w, http.StatusBadRequest, "folders names the same folder twice")
				return nil, "", nil, false
			}
			seen[ref] = true
		}
		name = uniqueName(folderName(name), used)
		out = append(out, event.WorkspaceFolderEntry{Name: name, FolderRef: ref})
	}
	return out, conn, typed, true
}

// Places are a workspace's folders as a job names them, when it has several
// (queue.Spec.Folders): one folder goes in FolderRef, as always.
func Places(w store.Workspace) []workspace.Place {
	if len(w.Folders) < 2 {
		return nil
	}
	out := make([]workspace.Place, len(w.Folders))
	for i, f := range w.Folders {
		out[i] = workspace.Place{Name: f.Name, Ref: f.FolderRef}
	}
	return out
}

// ModeOf is a workspace's mode as a job names it (queue.Spec.Mode):
// queue.ModeSandbox for a Sandbox workspace, else empty. Every job made of a
// workspace takes it from the record here, so its turn runs in the Sandbox
// wall under the permission rules.
func ModeOf(w store.Workspace) string {
	if w.Mode == store.ModeSandbox {
		return queue.ModeSandbox
	}
	return ""
}

// ForkOf is where a workspace made from another workspace's copy comes from,
// as a job names it, or nil for a workspace made from its folders.
func ForkOf(w store.Workspace) *queue.Fork {
	if w.From == nil {
		return nil
	}
	return &queue.Fork{Workspace: ids.WorkspaceID(w.From.Workspace), Checkpoint: w.From.Checkpoint}
}

// lastPart is the last part of a folder's path, as typed or as kept: ~ alone is
// the home.
func lastPart(p string) string {
	if p == "~" {
		return "home"
	}
	return path.Base(filepath.ToSlash(filepath.Clean(p)))
}

// folderName makes n a name a folder can sit under in a copy on any disk: one
// path part of letters, digits, '.', '_' and '-' (each other character is a
// '-', so two names that differ only in accents or case form never reach one
// disk as one folder), at most maxFolderName bytes, and not . or .. or .git.
func folderName(n string) string {
	b := []byte{}
	for _, r := range n {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b = append(b, byte(r))
		default:
			b = append(b, '-')
		}
		if len(b) == maxFolderName {
			break
		}
	}
	out := string(b)
	if out == "" || strings.Trim(out, ".") == "" || strings.EqualFold(out, ".git") {
		return "folder"
	}
	return out
}

// maxFolderName bounds a folder's name, so a suffix still fits in one path
// part (255 bytes on every disk we copy to).
const maxFolderName = 64

// uniqueName is n, or n-2, n-3 and so on, whichever used does not hold yet,
// matched without case: a Mac's disk does not tell Foo from foo.
func uniqueName(n string, used map[string]bool) string {
	out := n
	for i := 2; used[strings.ToLower(out)]; i++ {
		out = n + "-" + strconv.Itoa(i)
	}
	used[strings.ToLower(out)] = true
	return out
}
