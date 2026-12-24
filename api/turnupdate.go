package api

// POST /api/v0/updates: a running turn's agent asks for its copy to take in
// the person's folder (the update_files tool). Control never writes into a
// copy: it records the ask, and the turn's runner merges at the turn's next
// main-thread model call, while the agent waits for it, then tells the agent
// what came in by a note (queue/turnupdate.go, runner/turnupdate.go).

import (
	"errors"
	"net/http"

	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/toolreg"
)

// UpdateAsked is the answer to POST /api/v0/updates.
type UpdateAsked struct {
	Asked   bool   `json:"asked" doc:"Always true: the ask is recorded."`
	Message string `json:"message" doc:"What happens next, in words for the agent."`
}

// updateAskedText is what the agent reads when its ask is recorded.
const updateAskedText = "AgentBus takes the folder's changes into your files at your next step, while you wait for the model. " +
	"A note there says which files came in and which have conflict markers to resolve. Read it before you edit those files."

// updateLimits are the two accepted limits of an update, as the tool's
// description states them: nothing else of the turn changes files while it
// runs, and the one git checkout and editors have with an open file.
const updateLimits = "This expects that no other process of yours changes files while it runs: a change made at that moment can be undone or left out of the note. " +
	"A process you started that still holds a file open can keep writing to the old file, and that write is lost: stop your background processes before you call this."

const (
	updateOnlyTurns = "only an agent's turn token may ask for an update, for its own running turn"
	updateNoTurn    = "your turn is not running, so there is nothing to update"
	updateNoCopy    = "your turn works in the person's own folder, so there is nothing to update"
	updateNoBase    = "the folder's last applied state cannot be found, so nothing can be updated"
	updateApplying  = "an apply into the person's folder is running, so nothing was taken in; call update_files again in a moment"
)

func (a *API) askUpdate(w http.ResponseWriter, r *http.Request) {
	if a.cfg.Queue == nil {
		writeError(w, http.StatusNotFound, noTurns)
		return
	}
	c := callerOf(r)
	if c.Turn == "" || c.Session == "" {
		writeError(w, http.StatusForbidden, updateOnlyTurns)
		return
	}
	// The update is a note into the asking turn's own session.
	if !c.decideIn(a, w, "askUpdate", c.Session) {
		return
	}
	switch err := a.cfg.Queue.AskUpdate(queue.DefaultTeam, c.Turn); {
	case writeRevoked(w, err):
	case errors.Is(err, queue.ErrNotFound):
		writeError(w, http.StatusConflict, updateNoTurn)
	case errors.Is(err, queue.ErrNoCopy):
		writeError(w, http.StatusConflict, updateNoCopy)
	case errors.Is(err, queue.ErrNotApplicable):
		writeError(w, http.StatusConflict, updateNoBase)
	case errors.Is(err, queue.ErrApplyBusy):
		writeError(w, http.StatusConflict, updateApplying)
	case err != nil:
		a.internal(w)
	default:
		writeJSON(w, http.StatusAccepted, UpdateAsked{Asked: true, Message: updateAskedText})
	}
}

// updateRoutes are the route of a running turn's own update.
var updateRoutes = []route{
	{method: "POST", path: "/api/v0/updates", op: "askUpdate", level: policy.Write, in: inBody, res: policy.Session,
		tag:     "Workspaces",
		summary: "Update a running turn's files",
		doc: "Ask for the person's folder, as it is now, to be taken into your running turn's files (the update_files tool). Only an agent's turn token may call it, for its own turn, in a sandbox copy. No body is read. " +
			"The reply comes at once. Control never writes into a copy: at your turn's next model call, while your agent waits for the model, the runner saves your files as they stand, merges the folder's changes in (a line both changed gets conflict markers), and writes the result file by file. It never writes over a file changed since that save, such as by a command your agent left running: that file keeps its change, joined with the folder's where both are text, and what a file held when it was replaced at the last moment is saved outside the files, and the note gives that text (the next update's answer gives what is too long or not text). No file is written over in place: each is put in place by an atomic swap, with its mode. " +
			"New files are staged outside the copy, so nothing of AgentBus's own is ever a file of it. " +
			"In a workspace with several folders, the note names the folder that changed, one note for each, and the update takes in every folder that moved. " +
			"Two limits. The update expects that no other process of the turn changes files while it runs: a change made at that moment can be undone or left out of the note. And a process the agent started that still holds a file open keeps writing to the old file, and such a write is lost, as when an editor replaces a file. The agent should stop its background processes first. " +
			"While an apply of the workspace runs, the ask is refused with 409: ask again once it ends. From the first ask until the turn ends, the workspace is not applied or previewed (409), since the merges are recorded only at the turn's end. " +
			"A note in that call says which files came in, which have conflict markers and which were not written over. An apply refuses a file that was not written over, or whose content was replaced and saved, until a turn changes it. An ask still open when the agent ends is done then. Your turn's own changes never include the folder's: they are your edits before and after the merge, and a conflict you resolve counts as your edit. " +
			"Between turns, POST /api/v0/workspaces/{id}/update does the same for a workspace with no turn running.",
		at: atBody,
		replies: []reply{ok(202, UpdateAsked{}, "The ask is recorded."),
			fail(403, "Not an agent's turn token."),
			fail(404, "This service keeps no queue."),
			fail(409, "The turn is not running, works in the person's own folder, its folder's last applied state cannot be found, or an apply of its workspace is running: error says which."),
			storeFailed},
		serve: plain((*API).askUpdate)},
}

// updateFilesApp is update_files: one step over POST /api/v0/updates.
func updateFilesApp() toolreg.Tool {
	return toolreg.Tool{
		Name: "update_files",
		Description: "Take the person's folders' latest changes into your files, when AgentBus has told you a folder changed. It takes in every folder of your workspace that moved. " +
			"Your own edits are saved first and kept. At your next step a note says which files came in, and which have conflict markers (<<<<<<< and >>>>>>>) for you to resolve. " +
			"If a note says a file's earlier content is too long or not text to show, call this again and the answer gives it. " +
			updateLimits + " " +
			"It takes no inputs. It works only in a sandbox copy, and never changes the person's folder.",
		Inputs: map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
		Where:  toolreg.WhereControl,
		Run: toolreg.Run{Kind: toolreg.RunApp, App: &toolreg.App{
			Steps: []toolreg.Step{
				{StepID: "ask", OperationID: "askUpdate",
					Outputs: map[string]string{"message": "$response.body#/message"}},
			},
			Outputs: map[string]string{"message": "$steps.ask.outputs.message"},
		}},
	}
}
