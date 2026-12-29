package api

import (
	"errors"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/store"
)

// sessionNoPlace is why a session the record places in no workspace takes no turn.
const sessionNoPlace = "this session has no workspace to run in, so it takes no turns; start a new session"

// agentOver is the agent of session, bound, as it is now, or why the session takes
// no more turns for its sake. A command line is no agent's, and may still run there.
func (a *API) agentOver(session ids.SessionID, bound ids.AgentID) (ag agents.Agent, why string) {
	if a.cfg.Agents == nil || bound == "" {
		return ag, ""
	}
	ag, err := a.cfg.Agents.Resolve(bound)
	switch {
	case errors.Is(err, agents.ErrRemoved):
		return ag, sessionAgentRemoved(session).Error()
	case err != nil:
		return ag, sessionAgentGone
	}
	return ag, ""
}

// sessionWhys sets why on each of rows that takes no more turns, and its resumable
// false. The words are those a send is refused with, and the causes are asked in
// the order a send meets them (run, sessionTurnAgent, turnMayRun, the job's write,
// and the runner last), so a session with two says the one a send would. The queue
// is read once for all of rows. A runner's service has no queue, takes no turns and
// says nothing.
func (a *API) sessionWhys(c *caller, rows []*Session) error {
	if a.cfg.Queue == nil {
		return nil
	}
	over := func(s *Session, why string) { s.Why, s.Resumable = why, false }
	turns, refused := map[ids.SessionID]queue.Spec{}, map[ids.SessionID]string{}
	for _, s := range rows {
		id := ids.SessionID(s.ID)
		spec := queue.Spec{Workspace: ids.WorkspaceID(s.Workspace), Isolate: s.Mode == store.ModeCopy, Scratch: s.Scratch}
		if s.Scratch != "" {
			spec.Workspace = ids.WorkspaceID(s.Scratch)
		}
		// Only a session whose place the record does not hold is read alone: one
		// whose folder is still checked, or was refused, and one with none.
		if !s.Placed {
			w, scratch, check, no, found, err := a.place(ids.WorkspaceID(s.Workspace))
			switch {
			case err != nil:
				return err
			case !found:
				over(s, sessionNoPlace)
				continue
			case no != "":
				j, err := a.cfg.Queue.Get(queue.DefaultTeam, check)
				if err != nil {
					return err
				}
				res, _ := queue.ReadResult(j.Result)
				refused[id] = queue.FolderRefused(res.Refused)
			}
			spec = queue.Spec{}
			placeOn(&spec, w, scratch)
		}
		ag, why := a.agentOver(id, ids.AgentID(s.AgentID))
		if why != "" {
			over(s, why)
			continue
		}
		spec.AgentID, spec.AgentName, spec.AgentMode, spec.AgentKey = ag.ID, ag.Name, ag.Mode, ag.KeyID
		turns[id] = spec
	}
	stopped, err := a.cfg.Queue.SessionsOver(queue.DefaultTeam, turns)
	if err != nil {
		return err
	}
	keys := map[string]error{}
	for _, s := range rows {
		id := ids.SessionID(s.ID)
		spec, ok := turns[id]
		if !ok {
			continue
		}
		if why, _ := queue.Refused(stopped[id]); why != "" {
			over(s, why)
			continue
		}
		ended, err := a.agentKeyEnded(spec.AgentKey, keys)
		switch {
		case err != nil:
			return err
		case ended != nil:
			over(s, a.endedWhy(c, ended)+keyEndedSo)
		case refused[id] != "":
			over(s, refused[id])
		case !s.Resumable && !s.Open && !s.Started.IsZero():
			// On the record, no run holds it open, and it cannot go on: AgentBus did
			// not make it, and no run gave it a resume id (store.Session.Resumable).
			over(s, run.NotMade)
		}
	}
	return nil
}

// agentKeyEnded is the queue.KeyEnded of an agent's key, or of one above it, and nil
// while it works. known holds the keys asked already.
func (a *API) agentKeyEnded(key string, known map[string]error) (ended, err error) {
	if key == "" || a.cfg.Keys == nil {
		return nil, nil
	}
	ended, asked := known[key]
	if !asked {
		ended = a.cfg.Keys.Live(queue.DefaultTeam, key)
		if ended != nil && !errors.Is(ended, queue.ErrTreeRevoked) {
			return nil, ended
		}
		known[key] = ended
	}
	return ended, nil
}
