package api

// DELETE /api/v0/sessions/{id}, and GET /api/v0/sessions/{id}/made, what it
// would end. A removal takes the session and every session below it, for good.
// The record keeps them all. The decision is one write of the record
// (store.RemoveSession); ending their work and removing their files follow from
// it (jobs/lifecycle.go), so a control that stops in between does them when it
// is back.

import (
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// RemovedSessions is the answer to DELETE /api/v0/sessions/{id}.
type RemovedSessions struct {
	Removed []string `json:"removed" doc:"The sessions removed: the one named, then those below it that were not removed before."`
	Stopped []string `json:"stopped" doc:"The turns of those sessions that were running and are asked to stop. Each reads canceled once its processes have ended."`
}

// SessionMade is what removing a session would end.
type SessionMade struct {
	Session  string         `json:"session" doc:"The session asked about."`
	Removed  *time.Time     `json:"removed,omitempty" doc:"When it was removed. The lists are then empty: there is nothing left to end."`
	Sessions []MadeSession  `json:"sessions" doc:"The sessions below it, which go too: those its turns opened, and those theirs did."`
	Running  []MadeTurn     `json:"running" doc:"The turns that would be stopped, in all these sessions."`
	Queued   []MadeTurn     `json:"queued" doc:"The turns that would be withdrawn: no runner has started them."`
	Messages []MadeMessage  `json:"messages" doc:"The messages that would be withdrawn: each waits for the running turn to take it in, or to run next."`
	Ons      []string       `json:"ons" doc:"The ons that would end: those that deliver into one of these sessions."`
	Runners  []MadeOnRunner `json:"runners" doc:"The machines that may hold files of these sessions: the scratch folder, the session's home, and its workspace's copy with any work in it that was not applied."`
	Hidden   int            `json:"hidden,omitempty" doc:"How many more sessions below it your key may not read. They would go too, if your key may remove them. Their turns, messages, ons and machines are not in these lists."`
}

// MadeSession is a session below another.
type MadeSession struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty" doc:"Its name, as GET /api/v0/sessions shows it."`
}

// MadeTurn is a turn that a removal would end.
type MadeTurn struct {
	Turn    string `json:"turn"`
	Session string `json:"session"`
}

// MadeMessage is a message that a removal would withdraw.
type MadeMessage struct {
	Message ids.MessageID `json:"message"`
	Session string        `json:"session"`
}

// MadeOnRunner is a machine that may hold files of the sessions.
type MadeOnRunner struct {
	ID   string `json:"id" doc:"The machine's id (con_ and 16 hex digits)."`
	Name string `json:"name,omitempty" doc:"Its name. Absent for a machine that was removed from AgentBus: what is on it stays until somebody removes it by hand."`
}

const (
	noSuchSession = "no such session"
	removesItself = "a turn may not remove the session it runs in, or one above it: it would stop itself. Ask the person, or the session above, to do it. Nothing was changed"
	treeGrows     = "sessions are still being opened below this one; send the request again. Nothing was changed"
	openerRemoved = "the session this turn runs in was removed, so it opens no session"
)

// treeTries bounds how often a removal reads the tree again because a turn in
// it opened one more session meanwhile.
const treeTries = 5

// removable is the sessions a removal of id takes, itself first: none when it
// was removed already. ok is false once it has answered.
func (a *API) removable(w http.ResponseWriter, id string) (tree []string, ok bool) {
	known, err := a.cfg.Store.Known(id)
	if err == nil && known {
		tree, err = a.cfg.Store.Tree(id)
	}
	switch {
	case err != nil:
		a.internal(w)
	case !known:
		writeError(w, http.StatusNotFound, noSuchSession)
	default:
		return tree, true
	}
	return nil, false
}

// DELETE /api/v0/sessions/{id}
func (a *API) removeSession(w http.ResponseWriter, r *http.Request, id string) {
	c := callerOf(r)
	for range treeTries {
		tree, ok := a.removable(w, id)
		if !ok {
			return
		}
		if c.Turn != "" && slices.Contains(tree, c.Session) {
			writeError(w, http.StatusConflict, removesItself)
			return
		}
		// The door asked about id. What goes with it is asked too, so a line
		// that keeps a session keeps it from a removal above it.
		for _, s := range tree {
			if s != id && !c.decideIn(a, w, "removeSession", s) {
				return
			}
		}
		err := a.lifecycle().Change(func() error {
			return a.withLive(r, func() error {
				return a.cfg.Store.RemoveSession(id, tree, jobs.EventBy(c.actor()), a.cfg.Now())
			})
		})
		switch {
		case errors.Is(err, store.ErrTreeGrew):
			continue
		case writeRevoked(w, err):
			return
		case err != nil:
			a.internal(w)
			return
		}
		a.answerRemoved(w, id)
		return
	}
	writeError(w, http.StatusConflict, treeGrows)
}

// answerRemoved answers a removal from what the record and the queue hold of
// it, so the same request sent again gets the same answer.
func (a *API) answerRemoved(w http.ResponseWriter, id string) {
	gone, err := a.cfg.Store.RemovedWith(id)
	if err != nil {
		a.internal(w)
		return
	}
	out := RemovedSessions{Removed: gone, Stopped: []string{}}
	for _, s := range gone {
		if a.cfg.Queue == nil {
			break
		}
		turns, err := a.cfg.Queue.StoppedWith(queue.DefaultTeam, s)
		if err != nil {
			a.internal(w)
			return
		}
		out.Stopped = append(out.Stopped, turns...)
	}
	writeJSON(w, http.StatusOK, out)
}

// GET /api/v0/sessions/{id}/made
func (a *API) sessionMade(w http.ResponseWriter, r *http.Request, id string) {
	tree, ok := a.removable(w, id)
	if !ok {
		return
	}
	out := SessionMade{Session: id, Sessions: []MadeSession{}, Running: []MadeTurn{}, Queued: []MadeTurn{}, Messages: []MadeMessage{}, Ons: []string{}, Runners: []MadeOnRunner{}}
	if len(tree) == 0 {
		at, _, err := a.cfg.Store.RemovedAt(id)
		if err != nil {
			a.internal(w)
			return
		}
		out.Removed = &at
		writeJSON(w, http.StatusOK, out)
		return
	}
	c := callerOf(r)
	reads := tree[:0:0]
	for _, s := range tree {
		if s == id || c.keepsIn("sessionMade", s) {
			reads = append(reads, s)
		} else {
			out.Hidden++
		}
	}
	snap, err := a.cfg.Store.Snapshot()
	if err != nil {
		a.internal(w)
		return
	}
	titles := map[string]string{}
	for _, s := range snap.Sessions {
		titles[s.ID] = s.Title
	}
	for _, s := range reads {
		if s != id {
			out.Sessions = append(out.Sessions, MadeSession{s, titles[s]})
		}
	}
	if a.cfg.Queue != nil {
		if err := a.madeOf(&out, reads); err != nil {
			a.internal(w)
			return
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// madeOf adds what the queue holds of sessions: their work, their ons and the
// machines they ran on.
func (a *API) madeOf(out *SessionMade, sessions []string) error {
	q := a.cfg.Queue
	var machines []string
	for _, s := range sessions {
		work, err := q.SessionWork(queue.DefaultTeam, s)
		if err != nil {
			return err
		}
		for _, t := range work {
			switch {
			case t.Message != "":
				out.Messages = append(out.Messages, MadeMessage{t.Message, s})
			case t.Taken:
				out.Running = append(out.Running, MadeTurn{t.Turn, s})
			default:
				out.Queued = append(out.Queued, MadeTurn{t.Turn, s})
			}
		}
		ws, _, err := a.cfg.Store.WorkspaceOf(ids.SessionID(s))
		if err != nil {
			return err
		}
		on, err := q.MachinesOf(queue.DefaultTeam, ws, s)
		if err != nil {
			return err
		}
		for _, m := range on {
			if m != "" && !slices.Contains(machines, m) {
				machines = append(machines, m)
			}
		}
	}
	ons, err := q.ListOns(queue.DefaultTeam)
	if err != nil {
		return err
	}
	for _, o := range ons {
		if o.Session != "" && slices.Contains(sessions, o.Session) {
			out.Ons = append(out.Ons, o.ID)
		}
	}
	rows, err := q.MachineRows(queue.DefaultTeam)
	if err != nil {
		return err
	}
	for _, m := range machines {
		v := MadeOnRunner{ID: m}
		for _, rn := range rows {
			if rn.MachineID() == m {
				v.Name = rn.Name
			}
		}
		out.Runners = append(out.Runners, v)
	}
	return nil
}
