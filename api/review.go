package api

import (
	"net/http"
	"regexp"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/queue"
)

const (
	badReview   = "send repository (a folder_ref) and commit (40 or 64 lowercase hex digits) together, for an agent, without a command, scratch or folder"
	reviewPlace = "a review needs a session with its own scratch on the repository's machine: omit session to open one"
)

var reviewCommit = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

func (b TurnRequest) validReview() bool {
	return queue.FolderRefShape.MatchString(b.Repository) && reviewCommit.MatchString(b.Commit) &&
		b.Command == "" && !agents.IsCommand(string(b.Agent)) && b.Scratch == "" && b.Folder == "" && b.FolderRef == ""
}

// reviewMachine applies the same reach as opening a workspace on a folder,
// but never opens one: a review writes only in a scratch of its own. Two
// reviews of one folder therefore have independent places in the queue.
func (a *API) reviewMachine(w http.ResponseWriter, r *http.Request, ref, on string) (string, bool) {
	who := callerOf(r)
	if !who.decide(a, w, "listFolders", object{}) {
		return "", false
	}
	if who.Turn != "" && !who.InFolder {
		writeError(w, http.StatusForbidden, agentNoWorkspace)
		return "", false
	}
	_, machine, status, msg, err := a.namedFolder(r, "", ref, on)
	if err != nil {
		a.internal(w)
		return "", false
	}
	if msg != "" {
		writeError(w, status, msg)
		return "", false
	}
	return machine, who.limits.makes(a, w, &WorkspaceRequest{FolderRef: ref, Machine: machine})
}
