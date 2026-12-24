package api

// POST /api/v0/workspaces, GET /api/v0/workspaces, GET /api/v0/workspaces/{id}
// and POST /api/v0/sessions. A workspace is where turns run: it owns the
// folder, the machine and the sandbox mode. A session is a label that groups a
// workspace's turns into a conversation. Each is created by its own POST, and a
// turn (POST /api/v0/turns) names the session its workspace comes from.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// requestHash is the SHA-256 of a request's fields, stored on the created
// event so a retry with the same idempotency_key and other fields is refused.
func requestHash(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(h[:])
}

// idempotentCreate is the one idempotency protocol every store-backed POST
// shares (his rule, 2026-11-21, after two review rounds found each hand-rolled
// copy drifting from POST /api/v0/turns). It is key-first: a key already used
// returns its noun through reply with no side effect (resolve is not called),
// or refuses with 409 (conflict) when the key carries other fields. On a fresh
// key it calls resolve to validate the rest, do any side effect and build the
// event with its id and idPath value set; the event is appended atomically
// under the key, and a concurrent first call that lost the race is reconciled
// the same way. hash is over the request's raw fields; resolve returns ok false
// once it has written its own error, and reply writes the created or found
// noun by id.
func (a *API) idempotentCreate(w http.ResponseWriter, r *http.Request, kind event.Kind, idPath, key, hash, conflict, newID string,
	resolve func() (event.Event, bool), reply func(id string)) {
	a.idempotentCreateWith(w, r, kind, idPath, key, hash, conflict, newID, resolve, nil, reply)
}

// idempotentCreateWith is idempotentCreate with an optional afterAppend hook
// that runs inside the same withLive lock right after a fresh AppendForKey
// stores the event (never calling back into the queue or key store).
func (a *API) idempotentCreateWith(w http.ResponseWriter, r *http.Request, kind event.Kind, idPath, key, hash, conflict, newID string,
	resolve func() (event.Event, bool), afterAppend func(id string) error, reply func(id string)) {
	if key != "" {
		id, hitHash, found, err := a.cfg.Store.CreatedByKey(kind, idPath, key)
		if err != nil {
			a.internal(w)
			return
		}
		if found {
			if hitHash != hash {
				writeError(w, http.StatusConflict, conflict)
				return
			}
			reply(id)
			return
		}
	}
	e, ok := resolve()
	if !ok {
		return
	}
	e.IdempotencyKey, e.RequestHash = key, hash
	var existingID, existingHash string
	var stored bool
	err := a.withLive(r, func() error {
		var err error
		existingID, existingHash, stored, err = a.cfg.Store.AppendForKey(e, idPath)
		if err != nil || !stored || afterAppend == nil {
			return err
		}
		return afterAppend(newID)
	})
	if writeRevoked(w, err) {
		return
	}
	if err != nil {
		a.internal(w)
		return
	}
	if !stored {
		if existingHash != hash {
			writeError(w, http.StatusConflict, conflict)
			return
		}
		reply(existingID)
		return
	}
	reply(newID)
}

const (
	workspaceConflict = "idempotency_key already made a workspace with other fields; send a new key"
	sessionConflict   = "idempotency_key already made a session with other fields; send a new key"
)

const (
	badWorkspace = "the body must be one JSON object with folder (an absolute path or ~/...) or folder_ref, and optionally machine, mode and idempotency_key"
	badFolder    = "folder must be an absolute path or start with ~/, at most 4096 bytes"
	badSession   = "the body must be one JSON object with workspace, or agent with folder or folder_ref, and optionally title and idempotency_key"
	// Refusals of a session made from a folder. Fixed wording.
	sessionFolderAndWorkspace = "send workspace, or folder or folder_ref with agent, not both"
	sessionFolderBoth         = "send folder or folder_ref, not both"
	sessionFolderNoAgent      = "a session made from a folder needs agent: its mode picks the workspace"
	sessionFolderNoKey        = "a session made from a typed folder needs idempotency_key: the answer is 202 until the folder's machine checks it, and the same request sent again makes the session"
)

// WorkspaceRequest is the body of POST /api/v0/workspaces.
type WorkspaceRequest struct {
	Folder    string `json:"folder,omitempty" doc:"An absolute path, or one starting with ~/ for the home of the user that machine's runner runs as, to a directory on the machine named by machine, that the runner can read. Typing it is the grant: that machine's runner checks and registers it, and the workspace keeps only its reference. The request answers 202 with the check, and the workspace is made once the folder is registered. One of folder or folder_ref is required."`
	FolderRef string `json:"folder_ref,omitempty" doc:"A folder's reference (fld_ and 16 hex digits), from GET /api/v0/folders, in place of folder."`
	Machine   string `json:"machine,omitempty" doc:"The machine that holds the folder (con_ and 16 hex digits). With folder: the machine whose runner checks it; absent, the only machine online. With folder_ref: absent, the one machine whose report lists the folder."`
	// Folders, in place of folder and folder_ref: a workspace with several
	// folders, all on one machine. Its copy holds each folder side by side
	// under one top, named by the folder's last path part.
	Folders []WorkspaceFolderRequest `json:"folders,omitempty" doc:"In place of folder and folder_ref: the folders of a workspace with several, 1 to 8, all on the machine named by machine. The workspace keeps each folder in order with a name: the last part of its path, in letters, digits, . _ and - (any other character becomes -), at most 64 bytes, and -2, -3 for a second of the same name. Its turns run at the top of one copy that holds each folder side by side under its name, and their changes name each file by its folder's name and its path inside the folder. Needs mode copy or sandbox."`
	// From, in place of folder, folder_ref and folders: the workspace is made
	// from another workspace's copy at one of its checkpoints.
	From *WorkspaceFromRequest `json:"from,omitempty" doc:"In place of folder, folder_ref and folders: make the workspace from another workspace's copy, as it was at one of its checkpoints. The new workspace has that workspace's folders, machine and mode (copy or sandbox, never direct). Its first turn makes its copy on the runner that holds the other workspace's copy: the files the checkpoint recorded, and the ignored folders (node_modules, build caches) as the other copy holds them then. That turn ends failed when the other copy no longer holds the checkpoint, or is gone. Its turns' changes are recorded like any, but never applied or updated: apply and update refuse it. Once a turn of it ends, AgentBus puts its copy away, as [workspaces] put_away_after_minutes allows, without the quiet time."`
	// FoldersOf, in place of folder, folder_ref, folders and from: a new
	// workspace of another workspace's folders (start_agent's first step).
	FoldersOf *WorkspaceFoldersOfRequest `json:"folders_of,omitempty" doc:"In place of folder, folder_ref, folders and from: make a new workspace of the same folders, on the same machine, as another workspace: the person's folders, never that workspace's copy, so the new copy starts from the folders as they are and holds none of that workspace's unapplied work. An empty object names your own turn's workspace; an API key must name one. A workspace you may not read is refused with 403."`
	// Agent: the saved agent the workspace is for, whose mode is the
	// default mode.
	Agent ids.AgentID `json:"agent,omitempty" doc:"Optional: the saved agent the workspace is made for (its id, from GET /api/v0/agents). With no mode, the workspace takes that agent's mode; for an agent's turn token, narrowed to its own when the agent's is wider (a Copy turn starting a Direct agent gets a copy). With mode, the mode must give the agent no more room than its own: 409 otherwise, and nothing is made. start_agent sends it."`
	Mode  string      `json:"mode,omitempty" doc:"The workspace's mode: direct, copy (the default) or sandbox. direct: turns run in the folder as it is, with no wall; of the permission rules only forbid applies. copy: turns run in a copy of the folder behind the Copy wall, and their changes are applied on request; it protects your code; of the permission rules only forbid applies. sandbox: as copy, in the Sandbox wall, and every turn runs under all the permission rules (allow, ask, forbid and the tool rules of the settings). A forbid applies in every mode. The rules guard against mistakes; the wall and Apply are the boundary. A runner that cannot build the mode's wall refuses its turns, saying why. With from, leave it out or send the other workspace's mode."`
	// sentHash: the hash of a request that names an agent, over its fields
	// as sent (agentKeyFirst). Its key is looked up before the agent's
	// mode, which can change, fills a field in, and every path that makes
	// its workspace records this hash, the folder check that makes one too.
	// A request with no agent hashes its fields as resolved, as before.
	sentHash string
	// IdempotencyKey makes a retry safe: the same key returns the same workspace.
	IdempotencyKey string `json:"idempotency_key,omitempty" doc:"Optional, 1 to 128 characters of A-Z, a-z, 0-9 and . _ : -. A retry with the same key returns the workspace the key first created and makes nothing new."`
}

// WorkspaceFolderRequest is one folder of POST /api/v0/workspaces' folders.
type WorkspaceFolderRequest struct {
	Folder    string `json:"folder,omitempty" doc:"An absolute path, or one starting with ~/, on the workspace's machine. One of folder or folder_ref is required."`
	FolderRef string `json:"folder_ref,omitempty" doc:"A folder's reference (fld_ and 16 hex digits), from GET /api/v0/folders, in place of folder."`
}

// WorkspaceFoldersOfRequest is POST /api/v0/workspaces' folders_of.
type WorkspaceFoldersOfRequest struct {
	Workspace string `json:"workspace,omitempty" doc:"The workspace whose folders the new one has (ws_ and 16 hex digits). Absent, for an agent's turn token: your own turn's workspace."`
}

// MaxWorkspaceFolders bounds a workspace's folders.
const MaxWorkspaceFolders = 8

// SessionRequest is the body of POST /api/v0/sessions.
type SessionRequest struct {
	Workspace      *string     `json:"workspace,omitempty" doc:"The workspace the session's turns run in (ws_ and 16 hex digits), from POST /api/v0/workspaces. Leave it out and send agent with folder or folder_ref to have AgentBus pick it from the agent's mode. Without either, a turn token that leaves it out opens the session in its own workspace, and the main token is refused. Sent empty, it answers 400 for every token. A workspace named here that gives agent more room than its mode is refused with 409."`
	Folder         string      `json:"folder,omitempty" doc:"In place of workspace, with agent: the folder the session works on, an absolute path or one starting with ~/ on the machine named by machine. Its machine's runner checks it first, so it needs idempotency_key: the answer is 202 with the folder check until the folder is registered, and the same request sent again then makes the session (201), or answers the check's refusal (400). AgentBus picks the workspace from the agent's mode, as for folder_ref."`
	FolderRef      string      `json:"folder_ref,omitempty" doc:"In place of workspace, with agent: the folder's reference (fld_ and 16 hex digits), from GET /api/v0/folders. AgentBus picks the workspace from the agent's mode: a copy agent gets a new copy of the folder, a sandbox agent a new Sandbox copy, and a direct agent the folder itself, in the folder's oldest direct workspace (made the first time). The workspace records which it is (mode), and the reply names it."`
	Machine        string      `json:"machine,omitempty" doc:"With folder or folder_ref: the machine that holds the folder (con_ and 16 hex digits), as POST /api/v0/workspaces reads it."`
	Title          string      `json:"title,omitempty" doc:"An optional name for the session, at most 120 characters. GET /api/v0/sessions shows it until a later rename or, without a title, the first message replaces it."`
	IdempotencyKey string      `json:"idempotency_key,omitempty" doc:"Optional, 1 to 128 characters of A-Z, a-z, 0-9 and . _ : -. A retry with the same key returns the session the key first created and makes nothing new."`
	Agent          ids.AgentID `json:"agent,omitempty" doc:"Optional: the session's agent, set as the session is made (event session.agent), so its row shows it from the start. A saved agent's id (GET /api/v0/agents), or shell for a command session, as run_command makes. Without it, the session's first agent's turn sets it. Every agent turn in the session then runs on it, and a turn naming another is refused with 409; a ! line (agent shell) runs in any session and changes nothing. In a session whose agent is shell, a turn must name shell. A removed or unknown agent is refused with 400. For a turn token that leaves workspace out, it also picks the workspace: When that agent's mode is narrower than your workspace's, AgentBus makes a new workspace of the agent's mode, recorded as made by your turn and marked asked, and opens the session there, so the agent never runs with more room than its mode. From a workspace that works in the folder as it is (a copy or sandbox agent), it is a copy of the same folders as they are, which hold your work. From a copy (a sandbox agent), it is made from your copy as it is now, your unapplied changes included; like any workspace made from another's copy, its own changes are kept in the record and never applied. Its copy is put away when a turn of it ends with nothing left to apply. An agent whose mode AgentBus does not know is refused with 409 before anything is made. Otherwise the session opens in your workspace, as without it. ask_agent and review_turn send it."`
	Reviews        string      `json:"reviews,omitempty" doc:"Optional, for a review session: a turn id, or changes for your own workspace's unapplied set. The session's turns may then read that turn (GET /api/v0/turns/{id}, its diff, changes and record), or your workspace's changes (GET /api/v0/workspaces/{id}/changes), even from a workspace of their own, and nothing else of yours beyond their own reach. A turn you may not read yourself is refused with 403; changes is for a turn token only. review_turn sends it."`
	Report         string      `json:"report,omitempty" doc:"For a session a turn token opens: when the opening turn's session hears back. done (the default): once, when this session's work is done, with its latest turn's reply; a turn that ends while this session still has something of its own in flight (a turn queued or running, a result delivered into it and not yet read, an ask, review or command it started that has not come back) reports nothing, and a turn that fails or is stopped with nothing in flight reports too. every: each turn's reply as it ends. none: never; read the record (GET /api/v0/turns?session=) or register an on (POST /api/v0/ons). An API key's sessions report to no session whatever it says."`
}

// ReportNone is SessionRequest.Report's choice to hear nothing: no on is made.
const ReportNone = "none"

// CreateSessionResponse is the answer to POST /api/v0/sessions.
type CreateSessionResponse struct {
	Session   string `json:"session" doc:"The new session's id. Name it as session on POST /api/v0/turns to run its turns."`
	Workspace string `json:"workspace" doc:"The workspace the session's turns run in."`
	Title     string `json:"title,omitempty" doc:"The session's name, when one was given."`
	// ReviewsWorkspace names the workspace a review of changes reads, so the
	// review prompt can name it when the session opened in another.
	ReviewsWorkspace string `json:"reviews_workspace,omitempty" doc:"For a session made with reviews changes: the workspace whose unapplied set it reviews, your own. Absent otherwise."`
}

// SessionCreated is the former name of CreateSessionResponse.
type SessionCreated = CreateSessionResponse

// createWorkspace serves POST /api/v0/workspaces.
func (a *API) createWorkspace(w http.ResponseWriter, r *http.Request) {
	var body WorkspaceRequest
	if !decodeObject(r, &body) {
		writeError(w, http.StatusBadRequest, badWorkspace)
		return
	}
	if msg := checkIdempotencyKey(body.IdempotencyKey); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if msg := body.checkMode(); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if body.Agent != "" && body.From != nil {
		// The agent's mode is the default and a mode sent may only narrow
		// it, so the mode is named by mode alone; a fork keeps its source's
		// mode, which is no agent's.
		writeError(w, http.StatusBadRequest, agentWithFrom)
		return
	}
	if body.Agent != "" {
		// The key first: a retry gets what its key made, whatever the
		// agent's mode is now (agentKeyFirst).
		if a.agentKeyFirst(w, r, &body) {
			return
		}
		if !a.agentMode(w, r, &body) {
			return
		}
	}
	if body.FoldersOf != nil && !a.foldersOf(w, r, &body) {
		return
	}
	if body.From != nil {
		a.createForkWorkspace(w, r, body)
		return
	}
	// Cheap validation, before the key check: a bad request is refused whether
	// or not it reuses a key, and at no side effect.
	if len(body.Folders) > 0 {
		if body.Folder != "" || body.FolderRef != "" {
			writeError(w, http.StatusBadRequest, "send folders, or folder or folder_ref, not both")
			return
		}
		if len(body.Folders) == 1 {
			// One folder is today's workspace, by whichever field it came in.
			body.Folder, body.FolderRef, body.Folders = body.Folders[0].Folder, body.Folders[0].FolderRef, nil
		}
	}
	// An agent's turn token makes a workspace only within its own authority,
	// checked here, once, for one folder or several; the workspace records the
	// turn that made it, which is how its session later reaches it.
	c := callerOf(r)
	if !c.limits.makes(a, w, &body) {
		return
	}
	maker := c.origin()
	if len(body.Folders) > 0 {
		a.createMultiWorkspace(w, r, body, maker)
		return
	}
	if (body.Folder == "") == (body.FolderRef == "") {
		writeError(w, http.StatusBadRequest, "send folder or folder_ref, not both and not neither")
		return
	}
	if body.Machine != "" && !queue.ConnectorShape.MatchString(body.Machine) {
		writeError(w, http.StatusBadRequest, "machine must be "+queue.ConnectorShape.String())
		return
	}
	if body.FolderRef != "" && !queue.FolderRefShape.MatchString(body.FolderRef) {
		writeError(w, http.StatusBadRequest, "folder_ref must be "+queue.FolderRefShape.String())
		return
	}
	sandbox := body.mode() != store.ModeDirect
	hash := body.hashOr(requestHash(withMaker(withMode([]string{body.Folder, body.FolderRef, body.Machine, strconv.FormatBool(sandbox)}, body), maker)...))
	if body.Folder != "" {
		// A typed folder is checked on its machine first, as a job; the
		// workspace is made once it is registered (typedfolder.go).
		if a.cfg.Queue == nil {
			writeError(w, http.StatusNotFound, noTurns)
			return
		}
		if !typedFolderShape(body.Folder) {
			writeError(w, http.StatusBadRequest, badFolder)
			return
		}
		sb := sandbox
		a.typedWorkspace(w, r, body.Machine, []string{body.Folder}, body.IdempotencyKey, hash, body.sentHash,
			event.Event{Sandbox: &sb, Mode: body.eventMode(), Origin: maker})
		return
	}
	id := queue.NewID("ws_")
	a.idempotentCreate(w, r, event.WorkspaceCreated, "$.workspace", body.IdempotencyKey, hash, workspaceConflict, id,
		func() (event.Event, bool) {
			ref, conn := body.FolderRef, body.Machine
			if conn == "" && a.cfg.Queue != nil {
				// A folder_ref with no machine is on the machine whose report
				// holds it, when only one does: control has no machine of its
				// own, in agentbus up as in agentbus server. A bare service with
				// no queue (a test) runs no turns and keeps the empty machine.
				var msg string
				if conn, msg = a.machineOfRef(ref); msg != "" {
					if msg == "internal" {
						a.internal(w)
					} else {
						writeError(w, http.StatusBadRequest, msg)
					}
					return event.Event{}, false
				}
			}
			sb := sandbox
			return event.Event{ID: "wc_" + id, Kind: event.WorkspaceCreated, Time: a.cfg.Now().UTC(),
				Workspace: id, FolderRef: ref, Machine: conn, Sandbox: &sb, Mode: body.eventMode(), Origin: maker}, true
		},
		func(wsID string) { a.replyWorkspace(w, wsID) })
}

// machineOfRef is the machine whose report holds the folder ref, when exactly
// one does; else msg says why not ("internal" for a read that failed).
func (a *API) machineOfRef(ref string) (machine, msg string) {
	all, err := a.cfg.Queue.Folders(queue.DefaultTeam)
	if err != nil {
		return "", "internal"
	}
	for _, f := range all {
		if f.Ref != ref || f.Machine == machine {
			continue
		}
		if machine != "" {
			return "", "folder_ref " + ref + " is on more than one machine; name its machine as machine, from GET /api/v0/folders"
		}
		machine = f.Machine
	}
	if machine == "" {
		return "", "a folder_ref needs machine, from GET /api/v0/folders"
	}
	return machine, ""
}

// badMode: a mode that names none.
const badMode = "mode must be direct, copy or sandbox"

// checkMode checks the body's mode. It answers why not, or "".
func (b *WorkspaceRequest) checkMode() string {
	switch b.Mode {
	case "", store.ModeDirect, store.ModeCopy, store.ModeSandbox:
		return ""
	}
	return badMode
}

// mode is the mode the body asks for: its mode, or copy without one.
func (b WorkspaceRequest) mode() string {
	if b.Mode != "" {
		return b.Mode
	}
	return store.ModeCopy
}

// eventMode is the body's mode as workspace.created holds it: direct, copy
// or sandbox, always named, so the record says which wall a workspace's turns
// run under without reading anything else.
func (b WorkspaceRequest) eventMode() string {
	return b.mode()
}

// withMode adds a Sandbox body's mode to its request hash's parts. Copy and
// direct hash as they always have.
func withMode(parts []string, b WorkspaceRequest) []string {
	if b.mode() == store.ModeSandbox {
		return append(parts, "mode", store.ModeSandbox)
	}
	return parts
}

// Refusals of a workspace an agent's turn token may not make. Fixed wording.
const (
	agentCopyRefused    = "an agent working in a Sandbox workspace may make only a Sandbox workspace: in a Copy one its turns would run without your permission rules"
	agentDirectRefused  = "an agent working in a copy may make only a workspace of mode copy or sandbox, a copy behind a wall: a workspace that works in a folder as it is would reach past its own"
	agentNoWorkspace    = "a turn token has no workspace, so it has no folders to make a workspace of"
	agentMachineRefused = "an agent makes workspaces only on its own workspace's machine"
	agentPathRefused    = "an agent working in a copy names folders by folder_ref, from GET /api/v0/workspaces/{id} of its own workspace, never by path"
	agentFolderRefused  = "an agent working in a copy may make a workspace only of folders its own workspace holds"
	// turnWorkspaceRefused: a session opened in a workspace outside the reach.
	turnWorkspaceRefused = "a turn token opens sessions only in the workspaces in its authority: its machine's when its own workspace works in the folder as it is, else its own workspace and the workspaces its session made"
)

// workspaceAuthority checks that the workspace body asks for is within g's
// reach (limit 1 of O2.3), and has written the 403 when it is not. The new
// workspace is on the machine of g's own workspace (machine is set to it when
// absent), and each folder is one g can already reach. A Direct workspace has
// no wall and reaches its whole machine, so any workspace of that machine,
// Direct too, adds no power (O2.3 replaced "copies only", his call
// 2026-11-24). A copy reaches only its own folders: what it makes is a copy, it
// names folders by folder_ref and each must be one of its own; a path is
// refused before any runner reads it, so a walled agent cannot probe the
// machine's disk. A workspace a copy makes is a copy whose folders are within
// its maker's, so a chain of makes never reaches further than the first.
func (a *API) workspaceAuthority(w http.ResponseWriter, g run.Grant, body *WorkspaceRequest) bool {
	refuse := func(msg string) bool {
		writeError(w, http.StatusForbidden, msg)
		return false
	}
	ownID, found, err := a.workspaceOf(g.Session)
	if err != nil {
		a.internal(w)
		return false
	}
	if !found {
		return refuse(agentNoWorkspace)
	}
	own, found, err := a.cfg.Store.Workspace(ownID)
	if err != nil {
		a.internal(w)
		return false
	}
	if !found {
		return refuse(agentNoWorkspace)
	}
	machine := a.machineOf(own)
	if body.Machine == "" {
		body.Machine = machine
	}
	// A Direct turn holds the person's grant, with no exception: it makes
	// any workspace the person may (his call, 2026-12-10).
	if g.Direct() {
		return true
	}
	if body.From != nil && body.From.Workspace != string(ownID) {
		// A workspace a turn makes from a copy, here, is made from its own
		// (an asked workspace): its files are the turn's own.
		return refuse(fromOutsideReach)
	}
	if body.Machine != machine {
		return refuse(agentMachineRefused)
	}
	// A Sandbox turn makes only Sandbox workspaces, so the permission rules
	// follow its work: one that names no mode gets it. A body that names a
	// mode keeps it, so the check below reads what would be made.
	if g.Policy.Mode == policy.Sandbox && body.Mode == "" {
		body.Mode = store.ModeSandbox
	}
	// The new workspace's policy must be within the turn's: the one
	// narrowing check (policy.Policy.Within).
	if !policy.Of(body.mode()).Within(g.Policy) {
		if body.mode() == store.ModeDirect {
			return refuse(agentDirectRefused)
		}
		return refuse(agentCopyRefused)
	}
	if body.From != nil {
		// Its folders are its maker's own.
		return true
	}
	holds := map[string]bool{}
	for _, f := range own.Folders {
		if f.FolderRef != "" {
			holds[f.FolderRef] = true
		}
	}
	asked := body.Folders
	if len(asked) == 0 {
		asked = []WorkspaceFolderRequest{{Folder: body.Folder, FolderRef: body.FolderRef}}
	}
	for _, f := range asked {
		if f.Folder != "" {
			return refuse(agentPathRefused)
		}
		if !holds[f.FolderRef] {
			return refuse(agentFolderRefused)
		}
	}
	return true
}

// withMaker adds the session of the turn that makes a workspace to its request
// hash's parts: the same idempotency_key sent by another maker is another
// request, never the first maker's workspace handed back. The person's
// requests hash as they always have.
func withMaker(parts []string, o *event.Origin) []string {
	if o == nil {
		return parts
	}
	return append(parts, "maker", o.Session)
}

// getWorkspace serves GET /api/v0/workspaces/{id}. A workspace still being
// made is 404, as before it is made, but says so and names its folder check,
// the state to wait on; one whose check was refused says why.
func (a *API) getWorkspace(w http.ResponseWriter, _ *http.Request, id string) {
	ws, check, refused, found, err := a.workspaceOrPending(ids.WorkspaceID(id))
	switch {
	case err != nil:
		a.internal(w)
	case !found:
		writeError(w, http.StatusNotFound, "no such workspace")
	case check == "":
		writeJSON(w, http.StatusOK, ws)
	case refused == queue.AwaitsGone:
		writeError(w, http.StatusNotFound, refused)
	case refused != "":
		writeError(w, http.StatusNotFound, "this workspace was not made: its folder check "+check+" was refused: "+refused)
	default:
		writeError(w, http.StatusNotFound, "this workspace is still being made: its folder check "+check+" runs; GET /api/v0/machine-actions/"+check+" says when it is done")
	}
}

// maxOutcomeID bounds the event query of GET /api/v0/workspaces/{id}/outcome.
const maxOutcomeID = 128

// workspaceOutcome serves GET /api/v0/workspaces/{id}/outcome?event=: the
// outcome of one apply, discard, update or close, by the event its 202 named.
func (a *API) workspaceOutcome(w http.ResponseWriter, r *http.Request, id string) {
	q := r.URL.Query()
	evt := q.Get("event")
	if len(q["event"]) != 1 || !strings.HasPrefix(evt, "evt_") || len(evt) > maxOutcomeID {
		writeError(w, http.StatusBadRequest, "event must be sent once: the event a workspace action's 202 named (evt_...)")
		return
	}
	if _, found, err := a.cfg.Store.Workspace(ids.WorkspaceID(id)); err != nil {
		a.internal(w)
		return
	} else if !found {
		writeError(w, http.StatusNotFound, "no such workspace")
		return
	}
	e, found, err := a.cfg.Store.WorkspaceOutcome(id, evt)
	if err != nil {
		a.internal(w)
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "no outcome with this event yet: the action has not run, or the event is not this workspace's")
		return
	}
	writeJSON(w, http.StatusOK, e)
}

// DiscardState is the answer to a workspace discard (POST
// /api/v0/workspaces/{id}/discard): queued, or nothing to drop.
type DiscardState struct {
	State   string `json:"state,omitempty" doc:"queued: the discard was queued, and the record's event named by event is its outcome once it has run. failed: refused, as error says (another apply, discard, update or close still waits)."`
	Already bool   `json:"already,omitempty" doc:"Nothing was unapplied, so nothing was dropped and nothing was queued."`
	Event   string `json:"event,omitempty" doc:"On queued: the id the record gives the discard's outcome. workspace.discarded with it says what was dropped (dropped_turns); workspace.failed with it explains the failure, including when the copy may already have changed. GET /api/v0/workspaces/{id}/outcome?event= reads it once it has run."`
	Error   string `json:"error,omitempty" doc:"Why the discard was refused."`
}

// discardWorkspace serves POST /api/v0/workspaces/{id}/discard: drop the
// workspace's unapplied changes, resetting its sandbox copy to the last applied
// state (or base). The person's folder is never touched.
func (a *API) discardWorkspace(w http.ResponseWriter, r *http.Request, id string) {
	if a.cfg.Queue == nil {
		writeError(w, http.StatusNotFound, noTurns)
		return
	}
	wsID := ids.WorkspaceID(id)
	ws, found, err := a.cfg.Store.Workspace(wsID)
	if err != nil {
		a.internal(w)
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "no such workspace")
		return
	}
	if !ws.Sandbox {
		writeError(w, http.StatusBadRequest, "this session works directly in your folder; only a sandbox copy can be discarded")
		return
	}
	j, _, err := a.cfg.Queue.Discard(queue.DefaultTeam, wsID, ws.Machine, askedBy(r))
	var removed *queue.RunnerRemovedError
	switch {
	case a.writeKeyEnded(w, r, err):
		return
	case errors.Is(err, queue.ErrAllApplied):
		writeJSON(w, http.StatusOK, DiscardState{Already: true})
		return
	case errors.Is(err, queue.ErrApplyBusy):
		writeJSON(w, http.StatusConflict, DiscardState{State: "failed", Error: "an apply or discard of this workspace is still running or waiting; wait for it to end before discarding"})
		return
	case errors.Is(err, queue.ErrSessionClosed):
		writeError(w, http.StatusBadRequest, "this workspace is closed, so its copy cannot be discarded")
		return
	case errors.Is(err, queue.ErrNotApplicable):
		writeError(w, http.StatusBadRequest, "this workspace's copy cannot be reset to its last applied state")
		return
	case errors.As(err, &removed):
		writeError(w, http.StatusServiceUnavailable, "the runner holding this workspace's copy was removed; nothing was discarded")
		return
	case errors.Is(err, queue.ErrMachineOffline):
		writeError(w, http.StatusServiceUnavailable, "the runner holding this workspace's copy has not been seen for a minute; nothing was discarded")
		return
	case errors.Is(err, queue.ErrFull):
		writeError(w, http.StatusTooManyRequests, "too many turns and applies are waiting; retry later")
		return
	case err != nil:
		a.internal(w)
		return
	}
	// The discard is a new job in the workspace lane, and the reply comes at
	// once, as Close's does: its outcome is the record's event it names.
	writeJSON(w, http.StatusAccepted, DiscardState{State: "queued", Event: jobs.OutcomeID(j)})
}

// CloseState is the state of a workspace close (POST
// /api/v0/workspaces/{id}/close): the copy removed to reclaim disk.
type CloseState struct {
	State   string `json:"state,omitempty" doc:"queued: the close was queued, and the record's event named by event is its outcome once it has run. closed: already is true. failed: refused, as error says (another apply, discard, update or close still waits)."`
	Already bool   `json:"already,omitempty" doc:"The workspace was already closed, so nothing was removed."`
	Event   string `json:"event,omitempty" doc:"On queued: the id the record gives the close's outcome. workspace.closed with it says the copy was removed; workspace.failed with it says why it was not. GET /api/v0/workspaces/{id}/outcome?event= reads it once it has run."`
	Error   string `json:"error,omitempty" doc:"Why the close was refused."`
}

// closeWorkspace serves POST /api/v0/workspaces/{id}/close: remove the
// workspace's copy to reclaim its disk. The person's folder is never touched,
// and the next turn rebuilds a fresh copy. Changes not applied when the close
// runs are dropped with the copy; the cockpit signals unapplied work so the
// person can apply or discard on the session first.
func (a *API) closeWorkspace(w http.ResponseWriter, r *http.Request, id string) {
	if a.cfg.Queue == nil {
		writeError(w, http.StatusNotFound, noTurns)
		return
	}
	wsID := ids.WorkspaceID(id)
	ws, found, err := a.cfg.Store.Workspace(wsID)
	if err != nil {
		a.internal(w)
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "no such workspace")
		return
	}
	if !ws.Sandbox {
		writeError(w, http.StatusBadRequest, "this session works directly in your folder; only a sandbox copy can be closed")
		return
	}
	j, _, err := a.cfg.Queue.CloseWorkspace(queue.DefaultTeam, wsID, ws.Machine, askedBy(r))
	var removed *queue.RunnerRemovedError
	switch {
	case a.writeKeyEnded(w, r, err):
		return
	case errors.Is(err, queue.ErrApplyBusy):
		writeJSON(w, http.StatusConflict, CloseState{State: "failed", Error: "an apply, discard, update or close of this workspace is still running or waiting; wait for it to end before closing"})
		return
	case errors.Is(err, queue.ErrSessionClosed):
		writeJSON(w, http.StatusOK, CloseState{State: "closed", Already: true})
		return
	case errors.As(err, &removed):
		writeError(w, http.StatusServiceUnavailable, "the runner holding this workspace's copy was removed; nothing was closed")
		return
	case errors.Is(err, queue.ErrMachineOffline):
		writeError(w, http.StatusServiceUnavailable, "the runner holding this workspace's copy has not been seen for a minute; nothing was closed")
		return
	case errors.Is(err, queue.ErrFull):
		writeError(w, http.StatusTooManyRequests, "too many turns and applies are waiting; retry later")
		return
	case err != nil:
		a.internal(w)
		return
	}
	// The close is a new job in the workspace lane, and the reply comes at
	// once, as a turn's does (0.6.7): its end is the record's
	// workspace.closed. A wait here held a caller that closed many workspaces
	// about 30 seconds each.
	writeJSON(w, http.StatusAccepted, CloseState{State: "queued", Event: jobs.OutcomeID(j)})
}

// UpdateState is the answer to a workspace update (POST
// /api/v0/workspaces/{id}/update): queued, or refused.
type UpdateState struct {
	State string `json:"state,omitempty" doc:"queued: the update was queued, and the record's event named by event is its outcome once it has run. failed: refused, as error says (another apply, discard or update still waits, or a merge while a turn runs or waits)."`
	Event string `json:"event,omitempty" doc:"On queued: the id the record gives the update's outcome. workspace.updated with it holds the result (updated, merged or conflict) and its files (conflicts, unresolved, unmergeable); workspace.failed with it says why nothing was merged. GET /api/v0/workspaces/{id}/outcome?event= reads it once it has run."`
	Error string `json:"error,omitempty" doc:"Why the update was refused."`
}

// UpdateRequest is the optional body of POST /api/v0/workspaces/{id}/update.
type UpdateRequest struct {
	Mode string `json:"mode,omitempty" doc:"Absent or update: a conflict changes nothing. merge: a conflict leaves the conflicting files in the copy with both sides between conflict markers and moves the folder baseline, so the agent's next turn combines them and Apply then writes only the session's work. A merge is refused with 409 while a turn of the workspace runs or waits."`
}

// updateWorkspace serves POST /api/v0/workspaces/{id}/update: merge the person's
// folder as it is now into the sandbox copy, so the session's work sits on top
// and the next apply writes only that work. The person's folder is never
// touched.
func (a *API) updateWorkspace(w http.ResponseWriter, r *http.Request, id string) {
	if a.cfg.Queue == nil {
		writeError(w, http.StatusNotFound, noTurns)
		return
	}
	wsID := ids.WorkspaceID(id)
	ws, found, err := a.cfg.Store.Workspace(wsID)
	if err != nil {
		a.internal(w)
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "no such workspace")
		return
	}
	if !ws.Sandbox {
		writeError(w, http.StatusBadRequest, "this session works directly in your folder; there is nothing to update into a copy")
		return
	}
	if ws.From != nil {
		writeError(w, http.StatusBadRequest, forkNotApplied)
		return
	}
	body, ok := decodeOptional[UpdateRequest](w, r, "the body must be a JSON object with an optional mode (update or merge), or empty")
	if !ok {
		return
	}
	if body.Mode != "" && body.Mode != "update" && body.Mode != "merge" {
		writeError(w, http.StatusBadRequest, "mode must be update or merge")
		return
	}
	j, _, err := a.cfg.Queue.Update(queue.DefaultTeam, wsID, ws.Machine, askedBy(r), body.Mode == "merge")
	var removed *queue.RunnerRemovedError
	switch {
	case a.writeKeyEnded(w, r, err):
		return
	case errors.Is(err, queue.ErrApplyBusy):
		writeJSON(w, http.StatusConflict, UpdateState{State: "failed", Error: "an apply, discard or update of this workspace is still running or waiting; wait for it to end before updating"})
		return
	case errors.Is(err, queue.ErrTurnBusy):
		writeJSON(w, http.StatusConflict, UpdateState{State: "failed", Error: "a turn of this workspace is running or waiting; merge once it ends"})
		return
	case errors.Is(err, queue.ErrSessionClosed):
		writeError(w, http.StatusBadRequest, "this workspace is closed, so its copy cannot be updated")
		return
	case errors.Is(err, queue.ErrNotApplicable):
		writeError(w, http.StatusBadRequest, "this workspace's copy cannot be updated from its folder")
		return
	case errors.As(err, &removed):
		writeError(w, http.StatusServiceUnavailable, "the runner holding this workspace's copy was removed; nothing was updated")
		return
	case errors.Is(err, queue.ErrMachineOffline):
		writeError(w, http.StatusServiceUnavailable, "the runner holding this workspace's copy has not been seen for a minute; nothing was updated")
		return
	case errors.Is(err, queue.ErrFull):
		writeError(w, http.StatusTooManyRequests, "too many turns and applies are waiting; retry later")
		return
	case err != nil:
		a.internal(w)
		return
	}
	// The update is a new job in the workspace lane, and the reply comes at
	// once, as Close's does: its outcome is the record's event it names.
	writeJSON(w, http.StatusAccepted, UpdateState{State: "queued", Event: jobs.OutcomeID(j)})
}

// ApplyRequest is the optional body of POST /api/v0/workspaces/{id}/apply.
type ApplyRequest struct {
	Turn string `json:"turn,omitempty" doc:"Apply the workspace's changes up to this turn (it and every earlier unapplied turn). Absent, or an empty body: up to the workspace's head turn, its latest with changes. A turn of another workspace is refused with 404."`
}

// applyNotSandbox: a direct workspace has nothing to apply.
const applyNotSandbox = "this workspace works in your folder as it is, not in an isolated copy, so its changes are already there: there is nothing to apply"

// applyWorkspace serves POST /api/v0/workspaces/{id}/apply: put the workspace's
// unapplied changes into the person's folder, up to the body's turn or the
// workspace's head turn. An API key, or a Direct turn's token as mayApply
// says; a Copy or Sandbox turn's never.
func (a *API) applyWorkspace(w http.ResponseWriter, r *http.Request, id string) {
	if a.cfg.Queue == nil {
		writeError(w, http.StatusNotFound, noTurns)
		return
	}
	wsID := ids.WorkspaceID(id)
	ws, found, err := a.cfg.Store.Workspace(wsID)
	if err != nil {
		a.internal(w)
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "no such workspace")
		return
	}
	if !ws.Sandbox {
		writeError(w, http.StatusBadRequest, applyNotSandbox)
		return
	}
	if ws.From != nil {
		writeError(w, http.StatusBadRequest, forkNotApplied)
		return
	}
	body, ok := decodeApplyBody(w, r)
	if !ok {
		return
	}
	// The target turn and every check are resolved in the queue under one lock
	// (ApplyWorkspace): the empty-body head is the record's (store.Applied),
	// the same fold head_turn shows and the preview reads.
	j, created, err := a.cfg.Queue.ApplyWorkspace(queue.DefaultTeam, wsID, body.Turn, askedBy(r))
	switch {
	case a.writeKeyEnded(w, r, err):
		return
	case errors.Is(err, queue.ErrAllApplied):
		// Nothing the workspace can apply: the folder already holds its changes.
		writeJSON(w, http.StatusOK, ApplyState{State: "applied", Already: true})
		return
	case errors.Is(err, queue.ErrNotFound):
		writeError(w, http.StatusNotFound, "no turn of this workspace has this id")
		return
	case errors.Is(err, queue.ErrNotApplicable):
		writeError(w, http.StatusBadRequest, a.whyNotApplicable(body.Turn))
		return
	case errors.Is(err, queue.ErrSessionClosed):
		writeError(w, http.StatusBadRequest, applySessionClosed)
		return
	case errors.Is(err, queue.ErrApplyBusy):
		writeError(w, http.StatusConflict, applyBusy)
		return
	case errors.Is(err, queue.ErrUpdateInTurn):
		writeError(w, http.StatusConflict, applyUpdateInTurn)
		return
	case errors.Is(err, queue.ErrTurnNotEnded):
		writeError(w, http.StatusConflict, applyTurnNotEnded)
		return
	case errors.Is(err, queue.ErrMachineOffline):
		writeError(w, http.StatusServiceUnavailable, applyOffline)
		return
	case errors.Is(err, queue.ErrFull):
		writeError(w, http.StatusTooManyRequests, "too many turns and applies are waiting; retry later")
		return
	case err != nil:
		a.internal(w)
		return
	}
	// The reply comes at once, as Close's does: a new apply, or one of the
	// same turn still waiting or running (its idempotency key, ApplyKey, makes
	// requests at once one job), is 202 with the record's event that will be
	// its outcome. Only an apply that already covers the turn and has ended is
	// read whole: it is the record's already. A call that made the job says
	// what it did, queued, as Discard and Close do: the job is read back after
	// it is recorded, and by then a runner may have taken it, or even ended it.
	if created {
		st := applyHead(j)
		st.State = "queued"
		writeJSON(w, http.StatusAccepted, st)
		return
	}
	st, err := a.applyStateOf(j)
	if err != nil {
		a.internal(w)
		return
	}
	if j.Ended == nil {
		writeJSON(w, http.StatusAccepted, st)
		return
	}
	st.Already = true
	writeJSON(w, http.StatusOK, st)
}

// decodeApplyBody reads the optional apply body: an empty body is no turn, a
// non-empty one must be a JSON object. It writes the 400 and returns false on a
// malformed body.
func decodeApplyBody(w http.ResponseWriter, r *http.Request) (ApplyRequest, bool) {
	return decodeOptional[ApplyRequest](w, r, "the body must be a JSON object with an optional turn, or empty")
}

// decodeOptional reads an optional JSON object body into a T: an empty body is
// the zero T. It writes the 400 with refusal and returns false on a malformed
// body.
func decodeOptional[T any](w http.ResponseWriter, r *http.Request, refusal string) (T, bool) {
	var body T
	data, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "the body could not be read")
		return body, false
	}
	// A non-empty body must be exactly one JSON object, the same as decodeObject:
	// null decodes into body with no error but is not an object, and a trailing
	// } or ] leaves json.Decoder.More() false, so both are refused here.
	if t := bytes.TrimLeft(data, " \t\r\n"); len(t) > 0 {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if t[0] != '{' || dec.Decode(&body) != nil || dec.More() || dec.Decode(&struct{}{}) != io.EOF {
			writeError(w, http.StatusBadRequest, refusal)
			return body, false
		}
	}
	return body, true
}

// WorkspacesPage is a page of workspaces.
type WorkspacesPage struct {
	Workspaces []store.Workspace `json:"workspaces" doc:"Every workspace, newest first: for a turn token, those in its authority."`
}

// listWorkspaces serves GET /api/v0/workspaces: the workspaces the caller's
// reach holds, every one for the owner.
func (a *API) listWorkspaces(w http.ResponseWriter, r *http.Request) {
	ws, err := a.cfg.Store.Workspaces()
	if err != nil {
		a.internal(w)
		return
	}
	// Each workspace is asked of the caller's policy, on every session of it
	// (read for the whole list at once), and of a turn token's reach.
	{
		c := callerOf(r)
		sessions, err := a.cfg.Store.WorkspaceSessions()
		if err != nil {
			a.internal(w)
			return
		}
		kept := make([]store.Workspace, 0, len(ws))
	each:
		for _, x := range ws {
			in := sessions[ids.WorkspaceID(x.ID)]
			for _, s := range in {
				if !c.keepsIn("listWorkspaces", s) {
					continue each
				}
			}
			if len(in) == 0 && !c.keepsIn("listWorkspaces", "") {
				continue
			}
			reached, err := c.everywhere(), error(nil)
			if !reached {
				reached, err = c.reaches(run.InWorkspace(ids.WorkspaceID(x.ID)))
			}
			if err != nil {
				a.internal(w)
				return
			}
			if reached {
				kept = append(kept, x)
			}
		}
		ws = kept
	}
	writeJSON(w, http.StatusOK, WorkspacesPage{Workspaces: ws})
}

// createSession serves POST /api/v0/sessions.
func (a *API) createSession(w http.ResponseWriter, r *http.Request) {
	var body SessionRequest
	if !decodeObject(r, &body) {
		writeError(w, http.StatusBadRequest, badSession)
		return
	}
	if msg := checkIdempotencyKey(body.IdempotencyKey); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	a.openSession(w, r, body, nil, func(s CreateSessionResponse) { writeJSON(w, http.StatusCreated, s) })
}

// openSession makes the session body asks for, or finds the one its
// idempotency key made, and hands it to done. Any other outcome (a refusal,
// a typed folder's 202) is answered on w, and done is not called. POST
// /api/v0/sessions and a first turn that names its folder (POST
// /api/v0/turns, firstTurn) both open sessions here. With plan, nothing is
// written: what opening it writes (the workspace, the session with its key,
// its agent, the opener's on) is put in plan for the turn's job to write
// (recordPlan), and done gets the session it will be.
func (a *API) openSession(w http.ResponseWriter, r *http.Request, body SessionRequest, plan *sessionPlan, done func(CreateSessionResponse)) {
	switch body.Report {
	case "", queue.OnReportDone, queue.OnReportEvery, ReportNone:
	default:
		writeError(w, http.StatusBadRequest, "report must be done, every or none")
		return
	}
	// A workspace sent empty names no workspace: it is refused, never read
	// as left out (gap 12-07: "workspace":"" made a session a turn was then
	// queued in).
	if body.Workspace != nil && *body.Workspace == "" {
		writeError(w, http.StatusBadRequest, "workspace must name a workspace: leave it out or send a workspace id, never an empty one")
		return
	}
	// The session's agent, read as it is now, once the key is known to make
	// a new session (resolve, below): a retry of a key that made one answers
	// it even when its agent was removed since. It is set once the session
	// is recorded (store.SetSessionAgent), a retry's too.
	var own agents.Agent
	readOwn := func() bool {
		if body.Agent == "" {
			return true
		}
		var err error
		if own, err = a.resolveAgent(body.Agent); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return false
		}
		return true
	}
	// A turn token creates a session in its own workspace (the ask opens one
	// beside the asker, in the same copy) or in one its session made; the main
	// token names any. The
	// asker is recorded on the session so only the token that opened a session
	// may start its turn (askChecks), now that asks share one workspace.
	c := callerOf(r)
	// A session made from a folder names no workspace: the agent's mode
	// picks it (agentWorkspace), once the request is known to be new.
	fromFolder := body.Folder != "" || body.FolderRef != ""
	if fromFolder {
		switch {
		case body.Workspace != nil:
			writeError(w, http.StatusBadRequest, sessionFolderAndWorkspace)
			return
		case body.Folder != "" && body.FolderRef != "":
			writeError(w, http.StatusBadRequest, sessionFolderBoth)
			return
		case body.Agent == "":
			writeError(w, http.StatusBadRequest, sessionFolderNoAgent)
			return
		case body.Machine != "" && !queue.ConnectorShape.MatchString(body.Machine):
			writeError(w, http.StatusBadRequest, "machine must be "+queue.ConnectorShape.String())
			return
		case body.FolderRef != "" && !queue.FolderRefShape.MatchString(body.FolderRef):
			writeError(w, http.StatusBadRequest, "folder_ref must be "+queue.FolderRefShape.String())
			return
		case body.Folder != "" && !typedFolderShape(body.Folder):
			writeError(w, http.StatusBadRequest, badFolder)
			return
		case body.Folder != "" && body.IdempotencyKey == "":
			writeError(w, http.StatusBadRequest, sessionFolderNoKey)
			return
		case a.cfg.Queue == nil:
			writeError(w, http.StatusNotFound, noTurns)
			return
		}
	} else if body.Machine != "" {
		writeError(w, http.StatusBadRequest, "machine goes with folder or folder_ref")
		return
	}
	var wsID ids.WorkspaceID
	if body.Workspace != nil {
		wsID = ids.WorkspaceID(*body.Workspace)
	}
	if wsID == "" && !fromFolder {
		// The grant's home when the body names none: an ask opens its session
		// beside the asker, in its own workspace.
		home, ok := c.limits.home(a, w)
		if !ok {
			return
		}
		wsID = home
	}
	if wsID != "" {
		may, err := c.May("createSession", run.InWorkspace(wsID))
		if err != nil {
			a.internal(w)
			return
		}
		if !may {
			writeError(w, http.StatusForbidden, turnWorkspaceRefused)
			return
		}
	}
	if !fromFolder && !sessionID.MatchString(string(wsID)) {
		writeError(w, http.StatusBadRequest, "workspace must be "+sessionID.String())
		return
	}
	asker := c.origin()
	title := ""
	if body.Title != "" {
		var msg string
		if title, msg = normalizeTitle(body.Title); msg != "" {
			writeError(w, http.StatusBadRequest, msg)
			return
		}
	}
	// The asker is part of the request: two turn tokens (or a turn token and the
	// API key) reusing one idempotency_key and title in the same workspace are
	// different asks, so the hash separates them (a shared key would otherwise
	// hand the second caller the first's session, with the wrong asker).
	askerSession := ""
	if asker != nil {
		askerSession = asker.Session
	}
	// The report is part of the ask too; the default adds nothing, so a
	// retry's hash from before 0.6.11 still matches.
	parts := []string{string(wsID), title, askerSession}
	if fromFolder {
		// The folder is the request's place in place of a workspace.
		parts = append(parts, "folder="+body.Folder, "folder_ref="+body.FolderRef, "machine="+body.Machine)
	}
	if body.Report != "" && body.Report != queue.OnReportDone {
		parts = append(parts, "report="+body.Report)
	}
	// The agent is part of the ask when it is sent; leaving it out adds
	// nothing, so a retry's hash from before 0.6.15 still matches.
	narrowFor := ""
	if body.Agent != "" {
		parts = append(parts, "agent="+string(body.Agent))
		if body.Workspace == nil && !fromFolder && asker != nil {
			// Only a session that leaves its workspace to AgentBus may get a
			// narrower one: a request naming the same workspace is another.
			narrowFor = string(body.Agent)
			parts = append(parts, "narrow")
		}
	}
	reviewsTurn, reviewsWS, ok := a.sessionReviews(w, c, body.Reviews)
	if !ok {
		return
	}
	if body.Reviews != "" {
		parts = append(parts, "reviews="+body.Reviews)
	}
	hash := requestHash(parts...)
	id := queue.NewID("")
	if plan != nil && body.IdempotencyKey != "" {
		// From the key: two sends of one request plan one session, so the
		// queue matches the second to the first's job by its key.
		id = requestHash("turn session", body.IdempotencyKey, hash)[:16]
	}
	var boundInTx ids.AgentID
	var boundDone bool
	var bindAgent func(string) error
	if body.Agent != "" {
		bindAgent = func(sID string) error {
			var err error
			boundInTx, err = a.cfg.Store.SetSessionAgent(ids.SessionID(sID), body.Agent, own.Harness, a.cfg.Now())
			if err == nil {
				boundDone = true
			}
			return err
		}
	}
	// resolve is the session.created to write, once the key is known to make a
	// new session.
	resolve := func() (event.Event, bool) {
		if !readOwn() {
			return event.Event{}, false
		}
		if fromFolder {
			p, ok := a.folderPlace(w, r, c, body)
			if !ok {
				return event.Event{}, false
			}
			p.plan = plan
			made, ok := a.agentWorkspace(w, r, c, own, p, askedWorkspaceID(id, body.IdempotencyKey, hash))
			if !ok {
				return event.Event{}, false
			}
			wsID = ids.WorkspaceID(made)
		}
		// A workspace still being made (its folder is being checked)
		// takes the session: its turns wait for the workspace
		// (pendingWorkspace). One whose check was refused does not.
		ws, _, refused, ok, err := a.workspaceOrPending(wsID)
		if plan != nil {
			ws, ok, err = plan.workspace, true, nil // as planned, written or not
		}
		if err != nil {
			a.internal(w)
			return event.Event{}, false
		}
		if !ok {
			writeError(w, http.StatusNotFound, "no such workspace")
			return event.Event{}, false
		}
		if refused != "" {
			writeError(w, http.StatusBadRequest, refused)
			return event.Event{}, false
		}
		switch {
		case fromFolder:
			// Picked from the agent's mode (agentWorkspace).
		case narrowFor != "":
			if ws.ID, ok = a.askedWorkspace(w, r, c, ws, narrowFor, askedWorkspaceID(id, body.IdempotencyKey, hash)); !ok {
				return event.Event{}, false
			}
		case body.Agent != "":
			// The caller named this workspace, and the session's agent is
			// bound with it, so a workspace that gives it more room than
			// its mode is refused now, as its first turn would be
			// (queue.ModeRefusal), before anything is recorded.
			// agentWorkspace holds every path where AgentBus picks.
			where := queue.Spec{Folder: ws.Folder, FolderRef: ws.FolderRef, Isolate: ws.Sandbox, Mode: ModeOf(ws), AgentID: body.Agent, AgentMode: own.Mode}
			if why := queue.ModeRefusal(queue.KindTurn, where); why != "" {
				writeError(w, http.StatusConflict, why)
				return event.Event{}, false
			}
		}
		return event.Event{ID: "sc_" + id, Kind: event.SessionCreated, Time: a.cfg.Now().UTC(),
			Session: id, Workspace: ws.ID, Title: title, Origin: asker, ReviewsTurn: reviewsTurn, ReviewsWorkspace: reviewsWS}, true
	}
	if plan != nil {
		a.planSession(w, c, body, &own, asker, hash, id, plan, resolve, done)
		return
	}
	a.idempotentCreateWith(w, r, event.SessionCreated, "$.session", body.IdempotencyKey, hash, sessionConflict, id,
		resolve,
		bindAgent,
		func(sID string) {
			sWS, sTitle, ok, err := a.cfg.Store.SessionWorkspace(sID)
			if err != nil || !ok {
				a.internal(w)
				return
			}
			// A retry runs this too, so a session recorded by a call that
			// failed before its on was made gets it now. Each follow-up write
			// also checks liveness: a revoke landing after session.created
			// stops here with 401 and leaves no on.
			if err := a.reportToOpener(sID, body.Report, c, asker); writeRevoked(w, err) {
				return
			} else if err != nil {
				a.internal(w)
				return
			}
			if body.Agent != "" {
				bound := boundInTx
				if !boundDone {
					err := a.withLive(r, func() error {
						var err error
						bound, err = a.cfg.Store.SetSessionAgent(ids.SessionID(sID), body.Agent, own.Harness, a.cfg.Now())
						return err
					})
					if writeRevoked(w, err) {
						return
					}
					if err != nil {
						a.internal(w)
						return
					}
				}
				if bound != body.Agent {
					writeError(w, http.StatusConflict, otherAgent(bound, body.Agent))
					return
				}
			}
			_, rWS, err := a.cfg.Store.SessionReviews(sID)
			if err != nil {
				a.internal(w)
				return
			}
			done(CreateSessionResponse{Session: sID, Workspace: sWS, Title: sTitle, ReviewsWorkspace: rWS})
		})
}

// askedWorkspaceID is the id of the workspace askedWorkspace makes for the
// session: from the request's idempotency key and hash when it has a key,
// so two calls with one key (at once, or a retry after one that stored the
// workspace and not the session) name one workspace, stored once; else
// from the session's id.
func askedWorkspaceID(session, key, hash string) string {
	if key == "" {
		return "ws_" + session
	}
	return "ws_" + requestHash("asked workspace", key, hash)[:16]
}

// askedWorkspace is the workspace an asked session opens in: the asker's
// own (ws), unless the asked agent's mode is narrower than ws's. Then
// agentWorkspace makes one of the agent's mode. An agent that is not saved,
// or no saved agents, leaves ws: its turn names it and is refused there as
// before. false once it has answered why not.
func (a *API) askedWorkspace(w http.ResponseWriter, r *http.Request, c *caller, ws store.Workspace, agent, id string) (string, bool) {
	if a.cfg.Agents == nil {
		return ws.ID, true
	}
	ag, err := a.cfg.Agents.Get(ids.AgentID(agent))
	if err != nil {
		return ws.ID, true
	}
	return a.agentWorkspace(w, r, c, ag, sessionPlace{asker: &ws}, id)
}

// sessionPlace is what a session that names no workspace starts from: the
// asker's own workspace (an ask), or one folder on its machine (a session
// made from a folder).
type sessionPlace struct {
	asker     *store.Workspace
	folderRef string
	machine   string
	// plan, when set, takes the workspace's write instead (openSession).
	plan *sessionPlan
}

// agentWorkspace is the one rule for the workspace of a session whose
// caller leaves it to AgentBus: the agent's mode picks it, so the agent
// never has more room than its mode (queue.ModeRefusal).
//
// From an asker's workspace: that workspace, when it gives the agent no
// more room than its mode. Else a new workspace of the agent's mode, marked
// asked: from the asker's folders as they are when it works in them as they
// are (they hold the asker's work), else from its copy as it is now (a fork,
// so the agent sees the asker's unapplied changes).
//
// From a folder: a copy or sandbox agent gets a new workspace of its mode,
// a copy of the folder; a direct agent gets the folder itself
// (folderDirectWorkspace). An agent with no mode (no saved agents) gets the
// default mode, a copy.
//
// What the caller may make is decided by workspaceAuthority, the one rule
// for every workspace a turn makes. A new workspace's id is id
// (askedWorkspaceID), stored once, so a call that gets here again with the
// same key finds it rather than making a second. An agent whose mode
// AgentBus does not know is refused with 409 before anything is made. false
// once it has answered why not.
func (a *API) agentWorkspace(w http.ResponseWriter, r *http.Request, c *caller, ag agents.Agent, p sessionPlace, id string) (string, bool) {
	mode := ag.Mode
	if ws := p.asker; ws != nil {
		where := queue.Spec{Folder: ws.Folder, FolderRef: ws.FolderRef, Isolate: ws.Sandbox, Mode: ModeOf(*ws), AgentID: ag.ID, AgentMode: mode}
		why := queue.ModeRefusal(queue.KindTurn, where)
		switch {
		case why == "":
			return ws.ID, true
		case mode != settings.ModeCopy && mode != settings.ModeSandbox:
			writeError(w, http.StatusConflict, why)
			return "", false
		case ws.Closed != nil:
			writeError(w, http.StatusConflict, askedFromClosed)
			return "", false
		}
	} else {
		if mode == "" {
			mode = agents.DefaultMode
		}
		switch mode {
		case settings.ModeDirect:
			return a.folderDirectWorkspace(w, r, c, p)
		case settings.ModeCopy, settings.ModeSandbox:
		default:
			writeError(w, http.StatusConflict, queue.ModeRefusal(queue.KindTurn, queue.Spec{AgentID: ag.ID, AgentMode: mode}))
			return "", false
		}
	}
	if made, found, err := a.cfg.Store.Workspace(ids.WorkspaceID(id)); err != nil {
		a.internal(w)
		return "", false
	} else if found {
		if p.plan != nil {
			p.plan.workspace = made
		}
		return made.ID, true
	}
	sb := true
	body := WorkspaceRequest{Mode: mode, Machine: p.machine, FolderRef: p.folderRef}
	ws := p.asker
	if ws != nil {
		body.Machine, body.FolderRef = ws.Machine, ""
		switch {
		case ws.Sandbox:
			body.From = &WorkspaceFromRequest{Workspace: ws.ID}
		case len(ws.Folders) > 1:
			for _, f := range ws.Folders {
				body.Folders = append(body.Folders, WorkspaceFolderRequest{Folder: f.Folder, FolderRef: f.FolderRef})
			}
		default:
			body.Folder, body.FolderRef = ws.Folder, ws.FolderRef
		}
	}
	if !c.limits.makes(a, w, &body) {
		return "", false
	}
	e := event.Event{ID: "wc_" + id, Kind: event.WorkspaceCreated, Time: a.cfg.Now().UTC(),
		Workspace: id, Machine: body.Machine, Sandbox: &sb, Mode: mode, Origin: c.origin(), Asked: ws != nil}
	switch {
	case ws == nil:
		e.FolderRef = body.FolderRef
	case body.From != nil:
		cp, ok := a.checkpointNow(w, r, c.Turn)
		if !ok {
			return "", false
		}
		e.MadeFrom = &event.WorkspaceFrom{Workspace: ws.ID, Checkpoint: cp}
	}
	if ws != nil {
		if len(ws.Folders) > 1 {
			for _, f := range ws.Folders {
				e.Folders = append(e.Folders, event.WorkspaceFolderEntry{Name: string(f.Name), Folder: f.Folder, FolderRef: f.FolderRef})
			}
		} else {
			e.Folder, e.FolderRef = ws.Folder, ws.FolderRef
		}
	}
	if p.plan != nil {
		p.plan.planWorkspace(e)
		return id, true
	}
	err := a.withLive(r, func() error {
		_, err := a.cfg.Store.AppendOnce(e)
		return err
	})
	if writeRevoked(w, err) {
		return "", false
	}
	if err != nil {
		a.internal(w)
		return "", false
	}
	return id, true
}

// folderDirectWorkspace is the workspace of a direct agent's session made
// from a folder: the folder itself, in the folder's oldest direct workspace
// on its machine (one folder, not made from a copy), so every direct
// session of a folder shares one. With none, one is made, under an id from
// the machine and the folder, so two sessions made at once make one. A
// turn token opens it only within its reach: one it makes is checked by
// workspaceAuthority, one it finds as any named workspace is. false once it
// has answered why not.
func (a *API) folderDirectWorkspace(w http.ResponseWriter, r *http.Request, c *caller, p sessionPlace) (string, bool) {
	all, err := a.cfg.Store.Workspaces()
	if err != nil {
		a.internal(w)
		return "", false
	}
	found := ""
	for _, x := range all {
		// Newest first, so the last match is the oldest.
		if x.Mode == store.ModeDirect && x.FolderRef == p.folderRef && x.Machine == p.machine && len(x.Folders) <= 1 && x.From == nil {
			found = x.ID
		}
	}
	if found != "" {
		may, err := c.May("createSession", run.InWorkspace(ids.WorkspaceID(found)))
		if err != nil {
			a.internal(w)
			return "", false
		}
		if !may {
			writeError(w, http.StatusForbidden, turnWorkspaceRefused)
			return "", false
		}
		if p.plan != nil {
			ws, ok, err := a.cfg.Store.Workspace(ids.WorkspaceID(found))
			if err != nil || !ok {
				a.internal(w)
				return "", false
			}
			p.plan.workspace = ws
		}
		return found, true
	}
	sb := false
	body := WorkspaceRequest{Mode: store.ModeDirect, Machine: p.machine, FolderRef: p.folderRef}
	if !c.limits.makes(a, w, &body) {
		return "", false
	}
	id := "ws_" + requestHash("direct workspace", body.Machine, body.FolderRef)[:16]
	e := event.Event{ID: "wc_" + id, Kind: event.WorkspaceCreated, Time: a.cfg.Now().UTC(),
		Workspace: id, FolderRef: body.FolderRef, Machine: body.Machine, Sandbox: &sb, Mode: store.ModeDirect, Origin: c.origin()}
	if p.plan != nil {
		p.plan.planWorkspace(e)
		return id, true
	}
	err = a.withLive(r, func() error {
		_, err := a.cfg.Store.AppendOnce(e)
		return err
	})
	if writeRevoked(w, err) {
		return "", false
	}
	if err != nil {
		a.internal(w)
		return "", false
	}
	return id, true
}

// folderPlace is the folder of a session made from one, by its reference
// and machine. A typed folder is checked on its machine first, as a
// folder.check machine action checks one, under the request's key: until it
// is registered this answers 202 with the check, and the same request sent
// again finds it. A turn token types a folder only where its reach is the
// whole machine. false once it has answered.
func (a *API) folderPlace(w http.ResponseWriter, r *http.Request, c *caller, body SessionRequest) (sessionPlace, bool) {
	if body.Folder == "" {
		machine := body.Machine
		if machine == "" {
			var msg string
			if machine, msg = a.machineOfRef(body.FolderRef); msg == "internal" {
				a.internal(w)
				return sessionPlace{}, false
			} else if msg != "" {
				writeError(w, http.StatusBadRequest, msg)
				return sessionPlace{}, false
			}
		}
		return sessionPlace{folderRef: body.FolderRef, machine: machine}, true
	}
	machine, status, msg := a.typedMachine(body.Machine)
	if msg != "" {
		a.typedRefused(w, status, msg)
		return sessionPlace{}, false
	}
	if reach, err := c.limits.machines(a); err != nil {
		a.internal(w)
		return sessionPlace{}, false
	} else if !reach.home(machine) {
		writeError(w, http.StatusForbidden, agentPathRefused)
		return sessionPlace{}, false
	}
	job, ok := a.checkFolders(w, r, queue.FolderRequest{Machine: machine, Paths: []string{body.Folder}, Key: "session." + body.IdempotencyKey})
	if !ok {
		return sessionPlace{}, false
	}
	if job.Ended == nil {
		act, _ := a.machineActionOf(job)
		writeJSON(w, http.StatusAccepted, act)
		return sessionPlace{}, false
	}
	res, refused := folderCheckOutcome(job)
	if refused != "" {
		writeError(w, http.StatusBadRequest, refused)
		return sessionPlace{}, false
	}
	return sessionPlace{folderRef: res.FolderRef, machine: machine}, true
}

// Refusals of an asked or review session. Fixed wording.
const (
	askedFromClosed  = "your workspace is closed, so no workspace can be made from it for the asked agent"
	reviewsBad       = "reviews must be a turn id, or changes for your own workspace's unapplied set"
	reviewsUnread    = "review_turn reviews only a turn you may read yourself: its reviewer may read the same turn and nothing more"
	reviewsChangesBy = "reviews changes names your own workspace's unapplied set, so only an agent's turn token may send it"
)

// ReviewsChanges is SessionRequest.Reviews's word for the asking turn's own
// workspace's unapplied set.
const ReviewsChanges = "changes"

// sessionReviews checks a session's reviews and answers what the session.created
// records: the turn, or the workspace whose changes it reviews. A turn must be
// one c may read: a review grants nothing c does not hold. false once it has
// answered why not.
func (a *API) sessionReviews(w http.ResponseWriter, c *caller, reviews string) (turn, ws string, ok bool) {
	switch {
	case reviews == "":
		return "", "", true
	case reviews == ReviewsChanges:
		if c.Turn == "" || c.Session == "" {
			writeError(w, http.StatusBadRequest, reviewsChangesBy)
			return "", "", false
		}
		own, found, err := a.workspaceOf(c.Session)
		if err != nil {
			a.internal(w)
			return "", "", false
		}
		if !found {
			writeError(w, http.StatusConflict, commandNoWorkspace)
			return "", "", false
		}
		// The review reads the workspace's unapplied changes: every
		// session's work in it.
		if !a.decideWorkspace(w, c, "workspaceChanges", own) {
			return "", "", false
		}
		return "", string(own), true
	case !sessionID.MatchString(reviews):
		writeError(w, http.StatusBadRequest, reviewsBad)
		return "", "", false
	}
	s, err := a.sessionOfTurn(reviews, "")
	if err != nil && !errors.Is(err, queue.ErrNotFound) {
		a.internal(w)
		return "", "", false
	}
	if s == "" {
		writeError(w, http.StatusNotFound, noTurn)
		return "", "", false
	}
	// The review reads the turn: the caller's policy decides getTurn on its
	// session.
	if !c.decideIn(a, w, "getTurn", s) {
		return "", "", false
	}
	may, err := c.May("getTurn", run.InSession(s))
	if err != nil {
		a.internal(w)
		return "", "", false
	}
	if !may {
		writeError(w, http.StatusForbidden, reviewsUnread)
		return "", "", false
	}
	return reviews, "", true
}

// typedFolderShape is whether a typed folder has a usable shape: absolute, or
// ~ or ~/... for the home of the folder's machine. Control only checks the
// shape and passes ~ on as typed: the folder may be on another machine,
// whose runner expands it against its own home (folders.Expand) and says
// whether the folder exists.
func typedFolderShape(f string) bool {
	return len(f) <= MaxFolder && (filepath.IsAbs(f) || f == "~" || strings.HasPrefix(f, "~/"))
}
