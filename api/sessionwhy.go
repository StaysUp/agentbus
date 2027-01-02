package api

import (
	"errors"

	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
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
// and the record are read once for all of rows. A runner's service has no queue,
// takes no turns and says nothing.
//
// An error is the record or the queue that cannot be read, which no row can answer
// without. What is wrong with one session's own rows never is one: that session says
// no why, and the others say theirs.
func (a *API) sessionWhys(c *caller, rows []*Session) error {
	if a.cfg.Queue == nil {
		return nil
	}
	over := func(s *Session, why string) { s.Why, s.Resumable = why, false }
	places, err := a.placesOf(rows)
	if err != nil {
		return err
	}
	turns, refused := map[ids.SessionID]queue.Spec{}, map[ids.SessionID]string{}
	for _, s := range rows {
		id := ids.SessionID(s.ID)
		spec := queue.Spec{Workspace: ids.WorkspaceID(s.Workspace)}
		if s.Scratch != "" {
			spec.Workspace, spec.Scratch = ids.WorkspaceID(s.Scratch), s.Scratch
		} else {
			spec.NotUsable = notUsable(s.Mode)
		}
		// The machine a turn names (placeOn): the one the session belongs to before
		// its first turn has run.
		at := places[spec.Workspace]
		spec.Machine = at.spec.Machine
		if !s.Placed {
			switch {
			case at.unread:
				continue // its row stays as the record has it, with no why
			case !at.found:
				over(s, sessionNoPlace)
				continue
			}
			spec, refused[id] = at.spec, at.refused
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
		if why, _ := a.whyRefused(c, stopped[id]); why != "" {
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

// placeAt is where the turns of a session run.
type placeAt struct {
	found   bool
	spec    queue.Spec // a turn's there: its place alone
	refused string     // why its folder check made no workspace (queue.FolderRefused)
	// unread: its folder check says nothing that can be read. Whether the session
	// takes turns is then not known, so its row says no why; a send answers.
	unread bool
}

// placesOf is the place of each of rows, by its workspace or scratch. The snapshot
// holds no place (store.Session.Placed) of one whose folder is still checked, or was
// refused; of one made since the snapshot; and of a session from before every session
// had a workspace. Of those last there may be thousands, for ever, so all are read in
// one read of the queue and one of the record.
func (a *API) placesOf(rows []*Session) (map[ids.WorkspaceID]placeAt, error) {
	var list []ids.WorkspaceID
	var checks []string
	for _, s := range rows {
		ws := ids.WorkspaceID(s.Workspace)
		if s.Scratch != "" {
			ws = ids.WorkspaceID(s.Scratch)
		}
		list = append(list, ws)
		if check, ok := checkOf(ws); ok && !s.Placed {
			checks = append(checks, check)
		}
	}
	if len(list) == 0 {
		return nil, nil
	}
	// The checks first: one that made its workspace had it in the record before it
	// ended, so none reads as refused whose workspace is there.
	jobs, err := a.cfg.Queue.JobsByID(queue.DefaultTeam, checks)
	if err != nil {
		return nil, err
	}
	places, err := a.cfg.Store.Places(list)
	if err != nil {
		return nil, err
	}
	out := make(map[ids.WorkspaceID]placeAt, len(list))
	for _, ws := range list {
		if p, ok := places[ws]; ok {
			at := placeAt{found: true, spec: queue.Spec{Workspace: ws, Machine: p.Machine}}
			if p.Scratch {
				at.spec.Scratch = ids.SessionID(ws)
			} else {
				at.spec.NotUsable = notUsable(p.Mode)
			}
			out[ws] = at
			continue
		}
		check, _ := checkOf(ws)
		j, ok := jobs[check]
		if !ok || !makes(j, ws) {
			continue
		}
		w, err := toMake(j, ws)
		if err != nil {
			out[ws] = placeAt{unread: true}
			continue
		}
		at := placeAt{found: true}
		placeOn(&at.spec, w, "")
		if j.Ended != nil {
			res, _ := queue.ReadResult(j.Result)
			at.refused = queue.FolderRefused(check, res.Refused)
		}
		out[ws] = at
	}
	return out, nil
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
