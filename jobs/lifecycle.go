package jobs

// The life of a session's files. A session's removal is a session.removed in
// control's record. The end of an agent's key, its own or one above it, ends
// the agent's work: that is a key.revoked, and removing an agent ends its key,
// so it is one too. Each is a decision: a removed session's work ends, and
// every machine that may hold its scratch, its home or its workspace's copy,
// or the agent's home, then removes it, and the record says what went
// (files.removed). Control touches no folder: it queues a job for each machine
// (queue/remove.go).
//
// The record comes first and the jobs are made from it. CatchUp reads the
// decisions past a cursor the record keeps, and carries each out once, so a
// control that stopped between the event and its jobs does it when it starts.

import (
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

// LifecycleRecord is what the lifecycle reads and writes of the record.
type LifecycleRecord interface {
	Last() int64
	Cursor(consumer string) (int64, error)
	Ack(consumer string, seq int64) error
	EventsOfKind(kind string, after int64, limit int) ([]store.KindEvent, error)
	AppendOnce(e event.Event) (bool, error)
	RemovedAt(session string) (time.Time, bool, error)
	OpenSessionsIn(ws ids.WorkspaceID, except string) (bool, error)
	WorkspaceOf(session ids.SessionID) (ids.WorkspaceID, bool, error)
	Workspace(id ids.WorkspaceID) (store.Workspace, bool, error)
}

var _ LifecycleRecord = (*store.Store)(nil)

// Lifecycle is control's part in the life of sessions' and agents' files. It
// keeps no state of its own.
type Lifecycle struct {
	Queue  *queue.Queue
	Record LifecycleRecord
	Logf   func(format string, args ...any)
}

// lifecycleKinds are the record's decisions, each read past a cursor of its
// own (lifecycleCursor).
var lifecycleKinds = []event.Kind{event.SessionRemoved, event.KeyRevoked}

func lifecycleCursor(k event.Kind) string { return "lifecycle/" + string(k) }

func (l *Lifecycle) logf(format string, args ...any) {
	if l.Logf != nil {
		l.Logf(format, args...)
	}
}

// Install makes the queue refuse a turn in a removed session, and place each
// turn in the record's order.
func (l *Lifecycle) Install() {
	l.Queue.LifecycleWith(queue.Lifecycle{
		Removed: func(session string) (bool, error) {
			_, gone, err := l.Record.RemovedAt(session)
			return gone, err
		},
		At: l.Record.Last,
	})
}

// Change runs write, which removes a session, with no turn made meanwhile, and
// then ends its work and queues what goes.
func (l *Lifecycle) Change(write func() error) error {
	if l.Queue == nil {
		return write()
	}
	return l.Queue.Lifecycled(func() error {
		if err := write(); err != nil {
			return err
		}
		// The removal is in the record: what could not be done now is done by
		// the next CatchUp.
		if err := l.catchUp(); err != nil {
			l.logf("lifecycle.queue_failed")
		}
		return nil
	})
}

// CatchUp queues the removals of every decision in the record that has none
// yet.
func (l *Lifecycle) CatchUp() error { return l.Queue.Lifecycled(l.catchUp) }

// lifecyclePage is how many decisions one read takes.
const lifecyclePage = 200

// catchUp is CatchUp with the lifecycle lock held.
func (l *Lifecycle) catchUp() error {
	for _, k := range lifecycleKinds {
		at, err := l.Record.Cursor(lifecycleCursor(k))
		if err != nil {
			return err
		}
		for {
			evs, err := l.Record.EventsOfKind(string(k), at, lifecyclePage)
			if err != nil {
				return err
			}
			for _, e := range evs {
				if err := l.decided(k, e); err != nil {
					return err
				}
				at = e.Seq
				if err := l.Record.Ack(lifecycleCursor(k), at); err != nil {
					return err
				}
			}
			if len(evs) < lifecyclePage {
				break
			}
		}
	}
	return nil
}

// decided carries out decision e of kind k. Every step may be done again.
func (l *Lifecycle) decided(k event.Kind, e store.KindEvent) error {
	if k == event.SessionRemoved {
		if err := l.Queue.EndSession(queue.DefaultTeam, e.Session); err != nil {
			return err
		}
		return l.removed(e)
	}
	// The home of every agent whose key this ended goes, once no turn of it is
	// left (queue/remove.go).
	below, removed, err := l.Queue.AgentsBelow(queue.DefaultTeam, e.KeyID)
	if err != nil {
		return err
	}
	for _, id := range below {
		why := event.RemovedKeyRevoked
		if removed[id] {
			why = event.RemovedAgentRemoved
		}
		if err := l.queue(queue.Removal{Event: e.ID, Seq: e.Seq, Why: why, Agent: id}, ""); err != nil {
			return err
		}
	}
	return nil
}

// removed queues what removal e takes: the session's scratch and home, and its
// workspace's copy unless a session that is not removed may use it.
func (l *Lifecycle) removed(e store.KindEvent) error {
	r := queue.Removal{Event: e.ID, Seq: e.Seq, Why: event.RemovedSession, Session: e.Session}
	machine := ""
	ws, found, err := l.Record.WorkspaceOf(ids.SessionID(e.Session))
	if err != nil {
		return err
	}
	if found {
		w, ok, err := l.Record.Workspace(ws)
		if err != nil {
			return err
		}
		r.Workspace = ws
		sandbox := w.Sandbox
		if ok {
			machine = w.Machine
		}
		if sandbox {
			if r.Shared, err = l.Record.OpenSessionsIn(r.Workspace, e.Session); err != nil {
				return err
			}
			r.Copy = !r.Shared
		}
	}
	return l.queue(r, machine)
}

// queue queues r on every machine that may hold something of it, and records
// each machine that can no longer be reached.
func (l *Lifecycle) queue(r queue.Removal, machine string) error {
	n, gone, err := l.Queue.QueueRemoval(queue.DefaultTeam, r, machine)
	if err != nil {
		return err
	}
	for _, m := range gone {
		id := "evt_rm_" + r.Event + "_" + m
		if r.Agent != "" {
			id += "_" + string(r.Agent) // one key's end may end several agents
		}
		e := removedEvent(id, r, m, queue.RemovedFiles{}, queue.MachineRemovedWhy, l.Queue.Now().UTC())
		if _, err := l.Record.AppendOnce(e); err != nil {
			return err
		}
	}
	if n > 0 {
		l.logf("lifecycle.removal_queued event=%s why=%s session=%s agent=%s machines=%d", r.Event, r.Why, r.Session, r.Agent, n)
	}
	return nil
}

// sharedWhy is why a removal left its workspace's copy.
const sharedWhy = "the copy stays: another session of its workspace may still use it"

// removedEvent is the files.removed of what machine did for r.
func removedEvent(id string, r queue.Removal, machine string, did queue.RemovedFiles, failed string, at time.Time) event.Event {
	kept := did.Kept
	if kept == "" && r.Shared {
		kept = sharedWhy
	}
	return event.Event{ID: id, Kind: event.FilesRemoved, Time: at, Machine: machine, Session: r.Session, Workspace: string(r.Workspace),
		Removed: &event.Removed{Why: r.Why, Event: r.Event, Agent: r.Agent, Home: did.Home, HomeBytes: did.HomeBytes, HomeGone: did.HomeGone,
			Scratch: did.Scratch, ScratchBytes: did.ScratchBytes,
			Copy: did.Copy, CopyBytes: did.CopyBytes, Kept: kept, Error: failed}}
}

// RemovedOf is the files.removed of remove job j, which ended with res.
func RemovedOf(j queue.Job, res queue.Result, at time.Time) (e event.Event, ok bool) {
	if j.Kind != queue.KindRemove || j.Spec.Remove == nil {
		return event.Event{}, false
	}
	var did queue.RemovedFiles
	if res.Removed != nil {
		did = *res.Removed
	}
	failed := ""
	if j.State != queue.Finished {
		failed = failedWhy(j, res.Refused)
	}
	return removedEvent(removedID(j), *j.Spec.Remove, j.Spec.Machine, did, failed, at), true
}

// Tick is the control loop's step: it queues what is due.
func (l *Lifecycle) Tick() {
	if err := l.CatchUp(); err != nil {
		l.logf("lifecycle.queue_failed")
	}
}
