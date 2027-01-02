package api

// /api/v0/agents/{id}/files/{path}: one of an agent's files. Its path, hash and
// size are in the agent's row, and its bytes in control's file store (filestore),
// kept before the row names them. Every write is a change of the agent: who may
// make it, If-Match and the version are those of the agent's edit.

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/filestore"
	"github.com/staysup/agentbus/homefiles"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

// AgentFile is one of an agent's files, as a read of the agent lists it.
type AgentFile struct {
	Path string `json:"path" doc:"Its path below the tool's config folder in the agent's home, such as CLAUDE.md or skills/review/SKILL.md."`
	homefiles.File
	Version string `json:"version,omitempty" doc:"On the reply to a write: the agent's new version, as GET /api/v0/agents/{id} has it."`
}

const agentsPath = "/api/v0/agents"

const (
	noAgentFile = "the agent has no file at that path"
	noFileStore = "control's file store could not be read or written"
	fileDamaged = "control's file store does not hold this file whole any more; save it again with a PUT"
)

// agentFilesOf are ag's files, by path.
func agentFilesOf(ag agents.Agent) []AgentFile {
	var out []AgentFile
	for p, f := range ag.Files {
		out = append(out, AgentFile{Path: p, File: f})
	}
	slices.SortFunc(out, func(a, b AgentFile) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// isAgentFile says p is the path of an agent's file route.
func isAgentFile(p string) bool {
	rest, ok := strings.CutPrefix(p, agentsPath+"/")
	_, after, in := strings.Cut(rest, "/")
	return ok && in && strings.HasPrefix(after, "files/")
}

// LoggedPath is the path of r as a log may have it: as it came, but for one that may
// name an agent's file, whose own path is left out. It is read from the parsed path,
// as the router reads it, so no spelling of the address hides one. For an address no
// route takes, with doubled slashes or dot parts, the rule is wider than the route: a
// part agents with a part files anywhere after it. It holds what the person wrote too.
func LoggedPath(r *http.Request) string {
	parts := strings.Split(r.URL.Path, "/")
	at := slices.Index(parts, "agents")
	file := isAgentFile(r.URL.Path)
	whole := strings.TrimSuffix(r.URL.Path, "/") == path.Clean(r.URL.Path)
	if !file && (whole || at < 0 || !slices.Contains(parts[at+1:], "files")) {
		return r.URL.EscapedPath()
	}
	id := "..."
	if file {
		id = url.PathEscape(parts[at+1])
	}
	return agentsPath + "/" + id + "/files/..."
}

// agentFileRoutes are the routes of one file. The actions are the agent's own.
func agentFileRoutes() []route {
	const pathDoc = "The file's path below the tool's config folder in the agent's home, with its slashes, such as CLAUDE.md or skills/review/SKILL.md."
	const which = "The tool's registry entry says which paths an agent may have: its instruction file (CLAUDE.md for Claude Code, AGENTS.md for Codex and OpenCode, GEMINI.md for Antigravity), any file in a skill's own folder (skills/<name>/, or config/skills/<name>/ for Antigravity), and any other .md file. " +
		"Outside a skill, no folder in the path may have a dot in its name, unless it ends in .md, and none may be a file the tool keeps there, such as its login. " +
		"Nothing else there can be given, so a login or a setting is never touched. A path has at most 200 bytes and no part that starts with a dot. No two may differ only in the case of their letters or in how an accent is stored, and none may be another's folder. "
	idDoc := "A saved agent's id. Another shape gets 404."
	return []route{
		{method: "GET", path: "/api/v0/agents/{id}/files/{path}", op: "getAgentFile", level: policy.Read, action: "getAgent", in: inNone, res: policy.Agent,
			idDoc: idDoc, pathDoc: pathDoc,
			tag:     "Agents",
			summary: "Get an agent's file",
			doc: "The bytes of one of the agent's files, as they were saved. GET /api/v0/agents/{id} lists the files, each with its path, size and hash. " +
				"ETag is the agent's version, not the file's: send it back in If-Match to write the file you read.",
			replies: []reply{{status: http.StatusOK, doc: "The file.", bytes: true}, badRequest, fail(404, "No such agent, or it has no file at that path."), fail(500, "Control's file store could not be read, or does not hold the file whole any more: error says which.")},
			serve:   (*API).getAgentFile},
		{method: "PUT", path: "/api/v0/agents/{id}/files/{path}", op: "putAgentFile", level: policy.Permissions, action: "updateAgent", in: inNone, res: policy.Agent,
			idDoc: idDoc, pathDoc: pathDoc,
			tag:     "Agents",
			summary: "Write an agent's file",
			doc: "Give the agent a file, or write one it has anew. The body is the file's bytes as they are, text or not. " + which +
				"A file is at most 1 MiB, and an agent has at most 2,000 files and 16 MiB in all. A write over a limit is refused and says which, and nothing is saved.\n\n" +
				"AgentBus holds the files, and each home has a read-only copy: at each of the agent's turns the runner makes the files there what they are here. So a write reaches every machine at the agent's next turn there, and a file you remove leaves each home then. " +
				"A change made in the home does not come back here: the next turn there moves the changed file to memory-kept in the home, and run.started names it in home_kept.\n\n" +
				"Only an agent whose home is its own (home agent), made from 0.7.8 on, has files. The change is an edit of the agent: its rules of who may make it hold, and its version moves up by one. " +
				"The bytes a write replaces stay in control's file store in this release.\n\n" + agentVersionDoc + "The reply's ETag is the agent's new version.",
			bodyBytes: true, bodyOpt: true,
			headers: agentWriteHeaders,
			replies: []reply{ok(200, AgentFile{}, "Saved."), badRequest, fail(404, "No such agent."), agentChanged, fail(413, "The file is over 1 MiB."), agentNoMatch, storeFailed},
			serve:   (*API).putAgentFile},
		{method: "DELETE", path: "/api/v0/agents/{id}/files/{path}", op: "removeAgentFile", level: policy.Permissions, action: "updateAgent", in: inNone, res: policy.Agent,
			idDoc: idDoc, pathDoc: pathDoc,
			tag:     "Agents",
			summary: "Remove an agent's file",
			doc: "Take one file out of the agent. It leaves each machine's home at the agent's next turn there. One that was changed in the home is moved to memory-kept there instead. Its bytes stay in control's file store in this release. " +
				"The change is an edit of the agent, as a write of a file is. No body is read.\n\n" + agentVersionDoc + "The reply's ETag is the agent's new version.",
			headers: agentWriteHeaders,
			replies: []reply{{status: 204, doc: "Removed.", empty: true}, badRequest, fail(404, "No such agent, or it has no file at that path."), agentChanged, agentNoMatch, storeFailed},
			serve:   (*API).removeAgentFile},
	}
}

func (a *API) getAgentFile(w http.ResponseWriter, r *http.Request, id string) {
	if !noBody(w, r) {
		return
	}
	if a.cfg.Agents == nil {
		writeError(w, http.StatusNotFound, noAgents)
		return
	}
	ag, err := a.cfg.Agents.Get(ids.AgentID(id))
	if err != nil {
		writeError(w, http.StatusNotFound, noAgent)
		return
	}
	f, ok := ag.Files[r.PathValue("path")]
	if !ok {
		writeError(w, http.StatusNotFound, noAgentFile)
		return
	}
	if a.cfg.Files == nil {
		writeError(w, http.StatusInternalServerError, noFileStore)
		return
	}
	data, err := a.cfg.Files.Read(r.Context(), f.Hash)
	switch {
	case errors.Is(err, filestore.ErrDamaged), errors.Is(err, filestore.ErrNotFound):
		writeError(w, http.StatusInternalServerError, fileDamaged)
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, noFileStore)
		return
	}
	setAgentVersion(w, ag)
	h := w.Header()
	// A page that opens it gets a download, never a page of this origin.
	h.Set("Content-Type", "application/octet-stream")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Disposition", "attachment")
	h.Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
}

func (a *API) putAgentFile(w http.ResponseWriter, r *http.Request, id string) {
	if a.cfg.Agents == nil {
		writeError(w, http.StatusNotFound, noAgents)
		return
	}
	match, ok := agentMatch(w, r)
	if !ok {
		return
	}
	at := r.PathValue("path")
	none := homefiles.FileOf(nil)
	// Asked before the body is read, of a file with no bytes: a caller who may not
	// write, and a write no bytes could put right, send and keep nothing.
	if a.fileRefused(w, r, ids.AgentID(id), at, &none, match) {
		return
	}
	data, err := io.ReadAll(r.Body)
	var big *http.MaxBytesError
	if errors.As(err, &big) || len(data) > homefiles.MaxFileBytes {
		writeError(w, http.StatusRequestEntityTooLarge, homefiles.FileTooBig)
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "the body, the file's bytes, did not arrive whole")
		return
	}
	f := homefiles.FileOf(data)
	// Asked again now that the file is known, and much may have changed while the
	// body came. The write asks it all once more.
	if a.fileRefused(w, r, ids.AgentID(id), at, &f, match) {
		return
	}
	if !a.keepFile(w, r.Context(), f, data) {
		return
	}
	ag, err := a.agentsAs(r).SetFile(ids.AgentID(id), at, f, match)
	if a.fileFailed(w, r, ids.AgentID(id), err) {
		return
	}
	setAgentVersion(w, ag)
	writeJSON(w, http.StatusOK, AgentFile{Path: at, File: f, Version: string(ag.Tag())})
}

// fileRefused answers why the caller may not give agent id the file f at path at, or,
// with no f, take out the one there, if it may not, and says whether it did. Every
// write of a file asks it, in one order: the door has asked whether the caller sees
// the agent, then comes whether its key is above the agent's (queue.Rules), then the
// version, the path and the file (agents.Store.CheckFile). So a caller who may not
// write learns nothing of the last three. It changes nothing.
func (a *API) fileRefused(w http.ResponseWriter, r *http.Request, id ids.AgentID, at string, f *homefiles.File, match agentrow.Version) bool {
	ag, err := a.cfg.Agents.Get(id)
	if err == nil && a.cfg.Queue != nil {
		err = a.cfg.Queue.Rules(queue.DefaultTeam, askedBy(r), []string{ag.KeyID})
	}
	if err == nil {
		err = a.cfg.Agents.CheckFile(id, at, f, match)
	}
	return a.fileFailed(w, r, id, err)
}

// fileFailed answers err, of a write of agent id's file or of its check, if there is
// one, and says whether it did.
func (a *API) fileFailed(w http.ResponseWriter, r *http.Request, id ids.AgentID, err error) bool {
	if errors.Is(err, agents.ErrNoFile) {
		writeError(w, http.StatusNotFound, noAgentFile)
		return true
	}
	return a.notAbove(w, r, question{do: "updateAgent", of: callerOf(r).agent(id)}, err) || a.agentFailed(w, r, err)
}

// keepFile keeps data, the bytes of f, in the store, or answers why it could not.
func (a *API) keepFile(w http.ResponseWriter, ctx context.Context, f homefiles.File, data []byte) bool {
	if a.cfg.Files == nil || a.cfg.Files.Put(ctx, f.Hash, bytes.NewReader(data)) != nil {
		writeError(w, http.StatusInternalServerError, noFileStore)
		return false
	}
	return true
}

func (a *API) removeAgentFile(w http.ResponseWriter, r *http.Request, id string) {
	if !noBody(w, r) {
		return
	}
	if a.cfg.Agents == nil {
		writeError(w, http.StatusNotFound, noAgents)
		return
	}
	match, ok := agentMatch(w, r)
	if !ok {
		return
	}
	at := r.PathValue("path")
	if a.fileRefused(w, r, ids.AgentID(id), at, nil, match) {
		return
	}
	ag, err := a.agentsAs(r).RemoveFile(ids.AgentID(id), at, match)
	if a.fileFailed(w, r, ids.AgentID(id), err) {
		return
	}
	setAgentVersion(w, ag)
	w.WriteHeader(http.StatusNoContent)
}
