package queue

// Copy is retired (0.7.7): no copy of a person's folder is made, no turn and no
// command runs in one that exists, and AgentBus touches none. A session that
// worked in one takes no more turns, and says so by the one rule here
// (WorksInCopy). Control refuses such a turn as it is asked for, before anything
// is made (turnRefusal), and the runner refuses a job an older control queued
// (runner.prepare). Neither ever puts it in the person's folder in the copy's
// place. The words are fixed, and the same on every path.

import (
	"strconv"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
)

// WorksInCopy says a job of spec, whose workspace is recorded as w (nil when
// the queue has no row of it), is one of a copy, or of the git worktree an older
// release made: its spec says so (isolate, a repo, a fork, several folders, which
// only a copy held), or its workspace's row alone says what it
// is, since a job an older build queued can lack them. A scratch is neither.
func WorksInCopy(spec Spec, w *Workspace) bool {
	if spec.Scratch != "" {
		return false
	}
	return spec.Isolate || spec.Repo != "" || spec.RepoRef != "" || spec.Fork != nil || len(spec.Folders) > 0 ||
		w != nil && (w.Kind == WorkspaceCopy || w.Kind == WorkspaceWorktree)
}

// CopySessionRetired is why a turn or a command of a session that worked in a
// copy does not start, and why no session opens in that copy. It is shown on the
// session before anything is sent too.
const CopySessionRetired = "This session worked in a copy of your folder, and Copy is retired, so the session takes no more turns. " +
	"Your folder is unchanged. Start a new session."

// turnRefusal is why a job of kind with spec, in session ("" for one it opens),
// may not be made, or nil: its workspace is a copy, or gives its agent more room
// than its mode (ModeRefusal). Every way to make a turn asks it: a caller's, a
// timer's and a step's (createAt), a delivered result (deliverResult) and a retry
// (retryTx).
func (q *Queue) turnRefusal(db querier, team, kind string, spec Spec, session ids.SessionID) (*ModeRefused, error) {
	var w *Workspace
	if kind == KindTurn || kind == KindExec {
		var err error
		if w, err = workspaceOf(db, Job{Team: team, Session: string(session), Spec: spec}); err != nil {
			return nil, err
		}
		if ws := CopyKey(spec.Workspace, string(session)); ws != "" && spec.Scratch == "" && q.place != nil {
			runs, err := q.place(ws)
			if err != nil {
				return nil, err
			}
			if !runs {
				spec.NotUsable = PlaceNotUsable
			}
		}
	}
	return turnRefusalIn(kind, spec, w), nil
}

// turnRefusalIn is turnRefusal with the workspace's row, w, read already.
func turnRefusalIn(kind string, spec Spec, w *Workspace) *ModeRefused {
	if (kind == KindTurn || kind == KindExec) && WorksInCopy(spec, w) {
		return &ModeRefused{Why: CopySessionRetired, Gone: true}
	}
	if kind == KindTurn || kind == KindExec {
		if why := placeRefusal(spec, w); why != "" {
			return &ModeRefused{Why: why}
		}
	}
	return ModeRefusal(kind, spec)
}

// TurnRefusal is turnRefusal of a turn not asked for yet, for a caller that
// refuses before it makes anything of its own.
func (q *Queue) TurnRefusal(team string, spec Spec, session ids.SessionID) (*ModeRefused, error) {
	return q.turnRefusal(q.rd, team, KindTurn, spec, session)
}

// CopyAgentRetired is why an agent saved in Copy mode does no work on a folder.
// It is never put in the folder as it is for it: nobody chose that. agent is what
// it is called.
func CopyAgentRetired(agent string) string {
	return event.Named("Agent "+strconv.Quote(agent), "This agent", func(agent string) string {
		return agent + " was saved in Copy mode, and Copy is retired, so it does no work on a folder. " +
			"Your folder is unchanged. Make a new agent from Packages."
	})
}

// CommandNoMode is why a command (shell) is refused on a folder with no
// workspace: a command has no mode to pick one by, and it is never put in the
// person's folder without their asking.
const CommandNoMode = "A command on a folder needs a workspace, and nothing ran. " +
	"To run it in the folder itself, make a workspace on that folder (POST /api/v0/workspaces with mode direct) " +
	"and run the command in a session there. Or send no folder: it runs in a scratch of its own."
