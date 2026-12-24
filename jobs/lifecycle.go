package jobs

// The life of a session's files. An archive, by the person or by retention,
// is a session.archived in control's record. The end of an agent's key, its own
// or one above it, ends the agent's work: that is a key.revoked, and removing an
// agent ends its key, so it is one too. Each is a decision: every machine that may hold the
// session's home, its workspace's copy or the agent's home then removes it,
// and the record says what went (files.removed). Control touches no folder: it
// queues a job for each machine (queue/remove.go).
//
// The record comes first and the jobs are made from it. CatchUp reads the
// decisions past a cursor the record keeps, and queues each one's jobs once,
// so a control that stopped between the event and its jobs makes them when it
// starts. The first read of an older record goes through all of it and finds
// nothing to do: an archive from before 0.7.2 says no why, and no agent's key is
// below a key revoked before agents had keys.

import (
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// LifecycleRecord is what the lifecycle reads and writes of the record.
type LifecycleRecord interface {
	Last() int64
	Cursor(consumer string) (int64, error)
	Ack(consumer string, seq int64) error
	EventsOfKind(kind string, after int64, limit int) ([]store.KindEvent, error)
	AppendOnce(e event.Event) (bool, error)
	SetArchived(e event.Event) (event.Event, bool, error)
	ArchiveOf(session string) (store.ArchiveMark, error)
	SessionUsedAfter(session string, seq int64) (bool, error)
	OpenSessionsIn(ws ids.WorkspaceID, except string) (bool, error)
	WorkspaceOf(session ids.SessionID) (ids.WorkspaceID, bool, error)
	Workspace(id ids.WorkspaceID) (store.Workspace, bool, error)
	Snapshot() (store.Snapshot, error)
}

var _ LifecycleRecord = (*store.Store)(nil)

// Lifecycle is control's part in the life of sessions' and agents' files. It
// keeps no state of its own.
type Lifecycle struct {
	Queue  *queue.Queue
	Record LifecycleRecord
	// Settings hold retention's days, off by default. Nil: nothing is archived
	// by itself.
	Settings settings.Store
	Logf     func(format string, args ...any)
}

// lifecycleKinds are the record's decisions, each read past a cursor of its
// own (lifecycleCursor).
var lifecycleKinds = []event.Kind{event.SessionArchived, event.KeyRevoked}

func lifecycleCursor(k event.Kind) string { return "lifecycle/" + string(k) }

// retainEvery is how often retention looks for idle sessions.
const retainEvery = 24 * time.Hour

func (l *Lifecycle) logf(format string, args ...any) {
	if l.Logf != nil {
		l.Logf(format, args...)
	}
}

// Install makes the queue bring an archived session back when a turn is asked
// for in it, and place each turn in the record's order.
func (l *Lifecycle) Install() {
	l.Queue.LifecycleWith(queue.Lifecycle{
		Archived: func(session string) (bool, error) {
			m, err := l.Record.ArchiveOf(session)
			return m.Archived, err
		},
		Wake: func(session string) error {
			// What the archive removes stands in the lane before the turn.
			if err := l.catchUp(); err != nil {
				return err
			}
			_, _, err := l.Record.SetArchived(event.Event{ID: queue.NewID("evt_"), Time: l.Queue.Now().UTC(), Session: session, ArchiveWhy: event.ArchiveMessage})
			return err
		},
		At: l.Record.Last,
	})
}

// Change runs write, which archives a session or brings one back, with no turn
// made meanwhile, and queues what an archive removes. What earlier archives
// remove is queued first, so a session brought back finds its removal in the
// lane before its next turn.
func (l *Lifecycle) Change(write func() error) error {
	if l.Queue == nil {
		return write()
	}
	return l.Queue.Lifecycled(func() error {
		if err := l.catchUp(); err != nil {
			return err
		}
		if err := write(); err != nil {
			return err
		}
		// The archive is in the record: what could not be queued now is
		// queued by the next CatchUp.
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

// decided queues what decision e of kind k removes, if it removes anything.
func (l *Lifecycle) decided(k event.Kind, e store.KindEvent) error {
	if k == event.SessionArchived {
		// An archive with no why is from before 0.7.2: only a view.
		if !e.Archived || e.Why == "" {
			return nil
		}
		return l.archived(e)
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

// archived queues what archive e removes: the session's home, and its
// workspace's copy unless another session of the workspace is open.
func (l *Lifecycle) archived(e store.KindEvent) error {
	r := queue.Removal{Event: e.ID, Seq: e.Seq, Why: e.Why, Session: e.Session}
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
		} else if qws, qm, isolate, queued, err := l.Queue.QueuedPlace(queue.DefaultTeam, e.Session); err != nil {
			return err
		} else if queued {
			// Its folder is still being checked, so the record has no
			// workspace yet. Its waiting turn names where it will run, and
			// the removal waits behind that turn.
			machine, sandbox = qm, isolate
			if qws != "" {
				r.Workspace = qws
			}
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

// sharedWhy is why an archive left its workspace's copy.
const sharedWhy = "the copy stays: another session of its workspace is open and may still use it"

// removedEvent is the files.removed of what machine did for r.
func removedEvent(id string, r queue.Removal, machine string, did queue.RemovedFiles, failed string, at time.Time) event.Event {
	kept := did.Kept
	if kept == "" && r.Shared {
		kept = sharedWhy
	}
	return event.Event{ID: id, Kind: event.FilesRemoved, Time: at, Machine: machine, Session: r.Session, Workspace: string(r.Workspace),
		Removed: &event.Removed{Why: r.Why, Event: r.Event, Agent: r.Agent, Home: did.Home, HomeBytes: did.HomeBytes, HomeGone: did.HomeGone,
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

// Tick is the control loop's step: it queues what is due and, once a day,
// archives idle sessions, if the person turned that on.
func (l *Lifecycle) Tick() {
	if err := l.CatchUp(); err != nil {
		l.logf("lifecycle.queue_failed")
	}
	due, err := l.Queue.RetentionDue(retainEvery)
	if err != nil {
		l.logf("lifecycle.retention_failed")
		return
	}
	if !due {
		return
	}
	n, err := l.Retain()
	if err != nil {
		l.logf("lifecycle.retention_failed")
	}
	if n > 0 {
		l.logf("lifecycle.sessions_archived n=%d why=retention", n)
	}
}

// Retain archives every session with no activity for the setting's days, by
// the queue's clock, and says how many. A session with a turn or a command
// waiting or running is left alone, and so is one somebody brought back within
// those days. The setting off, as it is by default, archives nothing, and so
// does a policy that cannot be read.
func (l *Lifecycle) Retain() (n int, err error) {
	if l.Settings == nil {
		return 0, nil
	}
	p, _, err := l.Settings.Policy()
	if err != nil {
		return 0, err
	}
	idle, on := p.ArchiveIdle()
	if !on {
		return 0, nil
	}
	snap, err := l.Record.Snapshot()
	if err != nil {
		return 0, err
	}
	now := l.Queue.Now().UTC()
	for _, s := range snap.Sessions {
		if s.Archived != nil || s.Open || now.Sub(s.Last) < idle {
			continue
		}
		did, rerr := l.retire(s, now, idle)
		if rerr != nil && err == nil {
			err = rerr // the others are still looked at
		}
		if did {
			n++
		}
	}
	return n, err
}

// retire archives s if it is still idle now that no turn can be made.
func (l *Lifecycle) retire(s store.Session, now time.Time, idle time.Duration) (did bool, err error) {
	err = l.Queue.Lifecycled(func() error {
		if busy, err := l.Queue.SessionBusy(queue.DefaultTeam, s.ID); err != nil || busy {
			return err
		}
		if used, err := l.Record.SessionUsedAfter(s.ID, s.LastSeq); err != nil || used {
			return err
		}
		if m, err := l.Record.ArchiveOf(s.ID); err != nil || m.Seq > 0 && now.Sub(m.Time) < idle {
			return err
		}
		_, changed, err := l.Record.SetArchived(event.Event{ID: queue.NewID("evt_"), Time: now, Session: s.ID, Archived: true, ArchiveWhy: event.ArchiveRetention})
		if err != nil {
			return err
		}
		did = changed
		return l.catchUp()
	})
	return did, err
}
