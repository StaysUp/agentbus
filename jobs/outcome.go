package jobs

// A job's outcomes in control's record (from 0.5): jobs.db holds what is
// needed to run work, events.db holds each outcome once. When a runner
// sends a job's finish, control saves it (queue.Accept); its one finisher
// then puts what the job did into the record, as an event (turn.changed,
// turn.applied), and then ends the job
// keeping only that event's id (queue.Result's *Event pointers): the
// record first, the finish second, so "finished" means "its outcome is in
// the record" (keepOutcomes). Readers read the outcome from the record by
// that id; a job from before 0.5 has no pointer and keeps its outcome in
// its result, which is read as it is. Nothing older is moved or rewritten.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/workspace"
)

// Finder reads one event of control's record by its id.
type Finder interface {
	EventByID(session, turn, id string) (event.Event, bool, error)
}

// ErrOutcomeMissing: a job names an outcome its record does not hold.
var ErrOutcomeMissing = errors.New("jobs: the job's outcome is not in the record")

// The ids of control's own outcome events, one per job, so a finish sent
// again stores each once.
// EventBy is who asked, as the record names it: the person (with the
// API key they asked with) or an agent's turn. Never a key's value.
func EventBy(b *queue.By) *event.By {
	if b == nil {
		return nil
	}
	return &event.By{Kind: b.Kind, Session: b.Session, Turn: b.Turn, Agent: b.Agent, KeyID: b.KeyID, KeyName: b.KeyName}
}

func changedID(j queue.Job) string { return "evt_tc_" + j.ID }
func appliedID(j queue.Job) string { return "evt_ta_" + j.ID }
func discardID(j queue.Job) string { return "evt_wd_" + j.ID }
func closedID(j queue.Job) string  { return "evt_wx_" + j.ID }
func keptID(j queue.Job) string    { return "evt_wk_" + j.ID }
func removedID(j queue.Job) string { return "evt_rm_" + j.ID }
func updateID(j queue.Job) string  { return "evt_wu_" + j.ID }

// turnUpdateID is the id of the workspace.updated of the i-th update turn
// job j's agent made while it ran.
func turnUpdateID(j queue.Job, i int) string { return turnUpdatePrefix(j) + strconv.Itoa(i) }

// turnUpdatePrefix starts the id of each update turn job j's agent made.
func turnUpdatePrefix(j queue.Job) string { return "evt_wu_" + j.ID + "_" }

// OutcomeID is the id the record gives the outcome of workspace job j (an
// apply, discard, update, close or put-away), fixed by the job when it is
// queued: the route that queued it names it in its 202, and the record holds
// the event once the job has run. A discard, update or close that did nothing
// records workspace.failed under the same id, so one request has one outcome.
// Empty for any other kind.
func OutcomeID(j queue.Job) string {
	switch j.Kind {
	case queue.KindApply:
		return appliedID(j)
	case queue.KindDiscard:
		return discardID(j)
	case queue.KindUpdate:
		return updateID(j)
	case queue.KindClose, queue.KindPutAway:
		return closedID(j)
	case queue.KindRemove:
		return removedID(j)
	}
	return ""
}

// failedActions names the action of each workspace job kind that records
// workspace.failed when it ends without doing its work.
var failedActions = map[string]string{
	queue.KindDiscard: "discard", queue.KindUpdate: "update",
	queue.KindClose: "close", queue.KindPutAway: "close",
}

// failedWhy is a failed action's error when its job carried no refusal of its
// own: the runner was lost, or the job was stopped. Fixed wording.
func failedWhy(j queue.Job, refused string) string {
	switch {
	case refused != "":
		return refused
	case j.Reason == queue.ReasonRunnerLost:
		return "the runner holding the copy stopped answering while it ran, so it did not finish; send it again"
	case j.State == queue.Cancelled:
		return "it was stopped before it finished; send it again"
	}
	return "it did not finish; send it again"
}

// FailedOf is the workspace.failed of workspace job j, which ended without
// doing its work: why is its refusal, or fixed words for one with none. ok is
// false for a kind that records none (an apply records workspace.applied).
func FailedOf(j queue.Job, refused string) (e event.Event, ok bool) {
	action, ok := failedActions[j.Kind]
	if !ok {
		return event.Event{}, false
	}
	f := &event.Failed{Action: action, Error: failedWhy(j, refused)}
	if b := j.Links.ApplyBy; b != nil {
		f.By = EventBy(b)
	}
	ws := queue.CopyKey(j.Spec.Workspace, j.Session)
	return event.Event{ID: OutcomeID(j), Kind: event.WorkspaceFailed, Time: endedAt(j), Workspace: string(ws),
		Session: j.Session, Failed: f, PutAway: PutAwayOf(j, "")}, true
}

// registeredID is the id of a folder's folder.registered, by its reference and
// machine rather than by the job, so the many folder jobs of one folder (one
// per workspace that types it) record it once.
func registeredID(ref, machine string) string {
	sum := sha256.Sum256([]byte(ref + "\x00" + machine))
	return "evt_fr_" + hex.EncodeToString(sum[:8])
}

// madeWorkspace is the workspace.created folder job j asked for
// (Spec.MakeWorkspace), with each typed folder's reference, in order, from
// refs, named by the job (queue.WorkspaceOfJob). refused says why it cannot
// be made: the registered folders name one folder twice, which only their
// machine could tell.
func madeWorkspace(e event.Event, refs []string, j queue.Job, now time.Time) (event.Event, string) {
	ws := queue.WorkspaceOfJob(j.ID)
	e.ID, e.Kind, e.Time, e.Workspace, e.Machine = "wc_"+ws, event.WorkspaceCreated, now, ws, j.Spec.Machine
	next, short := 0, false
	take := func() string {
		if next >= len(refs) {
			short = true // a typed folder with no reference: never recorded
			return ""
		}
		next++
		return refs[next-1]
	}
	if len(e.Folders) == 0 {
		if e.FolderRef == "" {
			e.FolderRef = take()
		}
	} else {
		e.Folders = append([]event.WorkspaceFolderEntry(nil), e.Folders...)
		seen := map[string]bool{}
		for i := range e.Folders {
			if e.Folders[i].FolderRef == "" {
				e.Folders[i].FolderRef = take()
			}
			if seen[e.Folders[i].FolderRef] {
				return e, "folders names the same folder twice"
			}
			seen[e.Folders[i].FolderRef] = true
		}
	}
	if short || next != len(refs) || (e.FolderRef == "" && len(e.Folders) == 0) {
		return e, "the machine's runner registered another number of folders than were typed; send it again"
	}
	return e, ""
}

// DiscardedOf is what a discard job dropped, from the job alone: the checkpoint
// its copy was reset to (the job's Restore, or "base" when none was applied),
// the unapplied turns it dropped (its AppliesTurns), and who asked (ApplyBy).
func DiscardedOf(j queue.Job) *event.Discarded {
	d := &event.Discarded{ResetTo: j.Spec.Restore, DroppedTurns: j.Links.AppliesTurns}
	if d.ResetTo == "" {
		d.ResetTo = "base"
	}
	if b := j.Links.ApplyBy; b != nil {
		d.By = EventBy(b)
	}
	return d
}

// UpdatedOf is what an update job did, from the job and its result res: the
// workspace.updated it is recorded as. A clean merge carries the new baseline
// (from) and merged (to) changesets and the folded turns; a conflict carries
// the files that conflicted and nothing else.
func UpdatedOf(j queue.Job, res queue.Result) *event.Updated {
	u := &event.Updated{}
	if b := j.Links.ApplyBy; b != nil {
		u.By = EventBy(b)
	}
	if res.Update.Clean() {
		u.Result = "updated"
		u.From, u.To = res.Update.From, res.Update.To
		u.FoldedTurns, u.HeadTurn = j.Links.AppliesTurns, j.Links.AppliesTurn
		u.TheirsCheckpoint, u.MergedCheckpoint = res.Update.TheirsCheckpoint, res.Update.MergedCheckpoint
		if len(res.Update.Unresolved) > 0 {
			u.Result = "merged"
			u.Unresolved = res.Update.Unresolved
		}
	} else {
		u.Result = "conflict"
		if res.Update != nil {
			u.Conflicts = res.Update.Conflicts
			u.Unmergeable = res.Update.Unmergeable
		}
	}
	return u
}

// errOutcome: the job's outcome could not be written to the record. Its
// finish is saved (queue.Accept), so it is ended later.
var errOutcome = errors.New("jobs: the job's outcome could not be written")

// keepOutcomes writes what job j did, as finish f says, into the record,
// and answers the result the job keeps in its place: the same result with
// each outcome named by its event's id (nil when nothing moved), and, for a
// finished review, the verdict and findings it reads from the reviewer's
// reply in the record (nil for any other job). End stores the verdict.
//
// Only the finisher calls it (finisher.go), from a saved finish, and then
// ends the job: End's one jobs.db transaction is the commit point, so no
// job is finished before its outcome is in the record, and no reader ever
// sees a finished job without it. The events' ids are fixed by the job, so
// a write done twice stores each once: a stop or a failed write before End
// leaves an event and an unfinished job, and the finisher's next pass
// writes the same event (no change) and then ends the job. This is the one
// place a job's outcomes are written; every kind goes through it.
//
// j is the job before End, still running. j.Ended is not set yet, so the
// events take control's time now, a moment before End's.
func keepOutcomes(rec Recorder, j queue.Job, f queue.Finish) (kept json.RawMessage, err error) {
	now := time.Now().UTC()
	// B15: a review is a normal turn, so there is no verdict to read from the
	// reply here. Its findings are the reviewer's reply, delivered as a turn.
	j.State, j.Reason, j.Result, j.Ended = f.Status, f.Reason, f.Result, &now
	res, err := queue.ReadResult(j.Result)
	if err != nil {
		return nil, nil // not ours to read; End takes it as it is
	}
	moved := false
	switch j.Kind {
	case queue.KindTurn:
		// A turn with a changeset is recorded even when its finish carried no
		// file list: the record alone says which turns are appliable.
		if (res.Changes == nil && res.Changeset == "") || res.ChangesEvent != "" || j.Turn == "" {
			break
		}
		session := assignedSession(j)
		if session == "" {
			break
		}
		// The updates the turn's agent made while it ran come first: each
		// moves the folder's baseline to the folder as it read it, so the
		// turn's changes after are applied against that (turnupdate.go).
		// The job keeps each one's two changesets, as an update job keeps
		// its own: a later apply or preview reads them, so they are blob
		// roots while the workspace is open (queue.BlobRoots, #248).
		var kept []queue.UpdateResult
		for i, u := range res.Updates {
			if !u.Clean() {
				continue
			}
			kept = append(kept, queue.UpdateResult{From: u.From, To: u.To})
			ws := queue.CopyKey(j.Spec.Workspace, j.Session)
			up := &event.Updated{Result: "updated", From: u.From, To: u.To, FoldedTurns: u.Folded,
				TheirsCheckpoint: u.TheirsCheckpoint, MergedCheckpoint: u.MergedCheckpoint,
				By: &event.By{Kind: "turn", Session: session, Turn: j.Turn, Agent: j.Spec.AgentID}}
			if len(u.Unresolved) > 0 {
				up.Result, up.Unresolved, up.Left = "merged", u.Unresolved, u.Left
			}
			e := event.Event{ID: turnUpdateID(j, i), Kind: event.WorkspaceUpdated, Time: now, Workspace: string(ws),
				Session: session, Turn: j.Turn, Updated: up}
			if _, err := rec.AppendOnce(e); err != nil {
				return nil, err
			}
		}
		res.Updates = kept
		// The changeset and checkpoint go on the event, apart from the file
		// list: a finish without a list records no list, not an empty one.
		cp := res.Checkpoint
		if res.Changes != nil {
			cp = res.Changes.To
		}
		e := event.Event{ID: changedID(j), Kind: event.TurnChanged, Time: now, Session: session, Turn: j.Turn,
			Changes: EventChanges(res.Changes), Changeset: res.Changeset, Checkpoint: cp}
		if _, err := rec.AppendOnce(e); err != nil {
			return nil, err
		}
		res.Checkpoint = cp
		res.Changes, res.ChangesEvent, moved = nil, e.ID, true
	case queue.KindApply:
		if res.AppliedEvent != "" || j.Links.AppliesTurn == "" {
			break
		}
		// workspace.applied names the workspace the apply ran in, so a
		// workspace's applied turn resolves by workspace id even when its applying
		// session is not its own id (an asked session's apply). A job with no
		// workspace (a pre-workspace apply) keys it by its session, its workspace.
		ws := queue.CopyKey(j.Spec.Workspace, j.Session)
		e := event.Event{ID: appliedID(j), Kind: event.WorkspaceApplied, Time: now, Workspace: string(ws), Session: j.Session,
			Turn: j.Links.AppliesTurn, Applied: AppliedOf(j, res)}
		if _, err := rec.AppendOnce(e); err != nil {
			return nil, err
		}
		res.Apply, res.Refused, res.AppliedEvent, moved = nil, "", e.ID, true
	case queue.KindDiscard:
		if res.DiscardedEvent != "" || res.FailedEvent != "" {
			break
		}
		if j.State != queue.Finished {
			moved, err = keepFailed(rec, j, &res)
			if err != nil {
				return nil, err
			}
			break
		}
		// workspace.discarded names the workspace whose copy was reset, keyed by
		// the workspace id, so a workspace's discard resolves by it even when the
		// discarding job has no session of its own.
		ws := queue.CopyKey(j.Spec.Workspace, j.Session)
		e := event.Event{ID: discardID(j), Kind: event.WorkspaceDiscarded, Time: now, Workspace: string(ws), Session: j.Session,
			Discarded: DiscardedOf(j)}
		if _, err := rec.AppendOnce(e); err != nil {
			return nil, err
		}
		res.Refused, res.DiscardedEvent, moved = "", e.ID, true
	case queue.KindClose, queue.KindPutAway:
		if res.ClosedEvent != "" || res.FailedEvent != "" {
			break
		}
		if j.State != queue.Finished {
			moved, err = keepFailed(rec, j, &res)
			if err != nil {
				return nil, err
			}
			break
		}
		ws := queue.CopyKey(j.Spec.Workspace, j.Session)
		e := event.Event{ID: closedID(j), Kind: event.WorkspaceClosed, Time: now, Workspace: string(ws), PutAway: PutAwayOf(j, "")}
		if _, err := rec.AppendOnce(e); err != nil {
			return nil, err
		}
		res.Refused, res.ClosedEvent, moved = "", e.ID, true
	case queue.KindRemove:
		e, ok := RemovedOf(j, res, now)
		if !ok || res.RemovedEvent != "" {
			break
		}
		// The copy is gone as after a close: the workspace's applied state
		// starts over. Before files.removed, so a reader of that one finds
		// the workspace closed. It is so whatever became of the home,
		// and only when this removal was to take the copy.
		if d := j.Spec.Remove; d.Copy && res.CopyGone {
			c := event.Event{ID: closedID(j), Kind: event.WorkspaceClosed, Time: now, Workspace: string(d.Workspace), Removed: e.Removed}
			if _, err := rec.AppendOnce(c); err != nil {
				return nil, err
			}
			res.ClosedEvent = c.ID
		}
		if _, err := rec.AppendOnce(e); err != nil {
			return nil, err
		}
		res.Refused, res.Status, res.Removed, res.RemovedEvent, moved = "", 0, nil, e.ID, true
	case queue.KindFolder:
		// Folders a person typed were checked and registered on their
		// machine's runner. folder.registered records each becoming known to
		// control, keyed by its reference and machine (not the job), so
		// repeated registrations of the same folder store it once. Written
		// here, before End, it survives the request that typed the folder
		// going away. No path: it is kept off control's disk.
		// No guard on res.Workspace: it is control's to set, below, never
		// the runner's, and a runner that sent one would otherwise skip the
		// workspace its check promised (Codex review, 2026-12-03). Every
		// write here is AppendOnce by a fixed id, so a second pass over a
		// kept result writes nothing new.
		if j.State != queue.Finished {
			break
		}
		// Places, like Workspace, is control's: rebuilt on each pass.
		res.Workspace, res.Places = "", nil
		refs := res.FolderRefs
		if len(refs) == 0 && res.FolderRef != "" {
			refs = []string{res.FolderRef}
		}
		for _, ref := range refs {
			if !queue.FolderRefShape.MatchString(ref) {
				refs = nil
				break
			}
		}
		if len(refs) == 0 {
			break
		}
		for _, ref := range refs {
			e := event.Event{ID: registeredID(ref, j.Spec.Machine), Kind: event.FolderRegistered,
				Time: now, FolderRef: ref, Machine: j.Spec.Machine}
			if _, err := rec.AppendOnce(e); err != nil {
				return nil, err
			}
		}
		// The workspace the request asked for on them, as one step after the
		// check: made here, so it is in the record whether or not anyone
		// waits for it, and named by the job, so a retry of the request names
		// it before it is made.
		if len(j.Spec.MakeWorkspace) == 0 {
			break
		}
		var asked event.Event
		if err := json.Unmarshal(j.Spec.MakeWorkspace, &asked); err != nil {
			res.Refused, res.Status, moved = "the workspace asked for could not be read; send it again", 400, true
			break
		}
		e, refused := madeWorkspace(asked, refs, j, now)
		if refused != "" {
			res.Refused, res.Status, moved = refused, 400, true
			break
		}
		if _, err := rec.AppendOnce(e); err != nil {
			return nil, err
		}
		res.Workspace, moved = e.Workspace, true
		// A turn that waited for it gets its folders (queue/awaits.go).
		for _, f := range e.Folders {
			res.Places = append(res.Places, workspace.Place{Name: ids.FolderName(f.Name), Ref: f.FolderRef})
		}
	case queue.KindUpdate:
		if res.UpdatedEvent != "" || res.FailedEvent != "" {
			break
		}
		if j.State != queue.Finished {
			moved, err = keepFailed(rec, j, &res)
			if err != nil {
				return nil, err
			}
			break
		}
		// workspace.updated names the workspace whose copy was merged, keyed by the
		// workspace id, so it resolves by it even when the update job has no session
		// of its own. Recorded on a clean merge and on a conflict alike.
		ws := queue.CopyKey(j.Spec.Workspace, j.Session)
		e := event.Event{ID: updateID(j), Kind: event.WorkspaceUpdated, Time: now, Workspace: string(ws), Session: j.Session,
			Updated: UpdatedOf(j, res)}
		if _, err := rec.AppendOnce(e); err != nil {
			return nil, err
		}
		res.UpdatedEvent, moved = e.ID, true
	}
	if !moved {
		return nil, nil
	}
	return json.Marshal(res)
}

// keepFailed writes the workspace.failed of discard, update or close job j,
// which ended without doing its work, and moves its refusal into it: res
// then names the event in its place. The routes answer before the job runs,
// so the record is the only place its refusal can reach the caller.
func keepFailed(rec Recorder, j queue.Job, res *queue.Result) (bool, error) {
	e, ok := FailedOf(j, res.Refused)
	if !ok {
		return false, nil
	}
	if _, err := rec.AppendOnce(e); err != nil {
		return false, err
	}
	res.Refused, res.Status, res.FailedEvent = "", 0, e.ID
	return true, nil
}

// PutAwayOf is a put-away job's why, for its workspace.closed or, with kept,
// its workspace.kept. nil for any other job.
func PutAwayOf(j queue.Job, kept string) *event.PutAway {
	if j.Kind != queue.KindPutAway {
		return nil
	}
	p := &event.PutAway{Queued: j.Created.UTC(), Kept: kept}
	if b := j.Links.Because; b != nil {
		p.On, p.Event = b.On, b.Event
	}
	if j.NotBefore != nil {
		p.Due = j.NotBefore.UTC()
	}
	return p
}

func endedAt(j queue.Job) time.Time {
	if j.Ended != nil {
		return j.Ended.UTC()
	}
	return time.Now().UTC()
}

// AppliedOf is what apply job j did, from its state and its result res as
// the runner sent it: the turn.applied it is recorded as.
func AppliedOf(j queue.Job, res queue.Result) *event.Applied {
	a := &event.Applied{Turns: j.Links.AppliesTurns, From: j.Spec.ApplyFrom, To: j.Spec.ApplyTo, Against: j.Spec.Against}
	if b := j.Links.ApplyBy; b != nil {
		a.By = EventBy(b)
	}
	if len(a.Turns) == 0 {
		a.Turns = []string{j.Links.AppliesTurn}
	}
	if res.Apply != nil {
		a.Files, a.Count, a.Truncated, a.Pruned = res.Apply.Files, res.Apply.Count, res.Apply.Truncated, res.Apply.Pruned
		if j.State != queue.Finished {
			a.Reason, a.Wrote, a.StoppedAt = queue.KnownReason(res.Apply.Reason), queue.KnownWrote(res.Apply.Wrote), res.Apply.StoppedAt
		}
		for _, c := range res.Apply.Conflicts {
			a.Conflicts = append(a.Conflicts, event.RefusedFile{Path: c.Path, Why: c.Why, Markers: c.Markers})
		}
	}
	switch {
	case j.State == queue.Finished:
		a.Result = "applied"
		if a.Files == nil {
			a.Files = []string{}
		}
	case j.State == queue.Failed && (j.Reason == queue.ReasonConflict || j.Reason == queue.ReasonSetup):
		a.Result, a.Error = "refused", res.Refused
	default:
		a.Result = "failed"
		a.Error = "the apply did not finish: it ended " + queue.TurnState(j.State)
		if j.Reason == queue.ReasonRunnerLost {
			a.Error = "the apply did not finish: its runner stopped answering"
			// Control cannot tell what the runner wrote before it went.
			a.Reason, a.Wrote = queue.ApplyRunnerLost, queue.WroteUnknown
		}
		if j.Reason != "" {
			a.Error += " (" + j.Reason + ")"
		}
		a.Error += ". Ask again: a file it already wrote counts as applied"
	}
	return a
}

// Changes is what turn job j changed: from the record by its pointer, or
// from its result for a job from before 0.5. nil when it holds none, as for a
// turn whose finish sent its changeset but no file list.
func Changes(rd Finder, j queue.Job) (*event.TurnChanges, error) {
	res, err := queue.ReadResult(j.Result)
	if err != nil || res.ChangesEvent == "" {
		return EventChanges(res.Changes), nil
	}
	e, ok, err := rd.EventByID(assignedSession(j), j.Turn, res.ChangesEvent)
	switch {
	case err != nil:
		return nil, err
	case !ok || e.Kind != event.TurnChanged:
		return nil, ErrOutcomeMissing
	}
	return e.Changes, nil
}

// EventChanges is c as the record holds it (turn.changed). nil for nil.
func EventChanges(c *workspace.Changes) *event.TurnChanges {
	if c == nil {
		return nil
	}
	out := &event.TurnChanges{Isolated: c.From != "" && c.To != "", From: c.From, To: c.To, Count: c.Count,
		Truncated: c.Truncated, Partial: c.Partial, DiffsCut: c.DiffsCut, DiffsWhy: c.DiffsWhy, ContentLeftOut: c.ContentLeftOut, Error: c.Error,
		Files: make([]event.ChangedFile, len(c.Files))}
	for i, f := range c.Files {
		out.Files[i] = event.ChangedFile{Path: f.Path, Change: f.Change, Size: f.Size, SHA256: f.SHA256,
			SHA256Before: f.SHA256Before, Diff: f.Diff, DiffLeftOut: f.DiffLeftOut, Content: f.Content}
	}
	return out
}

// WorkspaceChanges is c as the queue reads it (EventChanges the other way).
// nil for nil.
func WorkspaceChanges(c *event.TurnChanges) *workspace.Changes {
	if c == nil {
		return nil
	}
	out := &workspace.Changes{Kind: workspace.KindSnapshot, From: c.From, To: c.To, Count: c.Count, Truncated: c.Truncated,
		Partial: c.Partial, DiffsCut: c.DiffsCut, DiffsWhy: c.DiffsWhy, ContentLeftOut: c.ContentLeftOut, Error: c.Error,
		Files: make([]workspace.Change, len(c.Files))}
	for i, f := range c.Files {
		out.Files[i] = workspace.Change{Path: f.Path, Change: f.Change, Size: f.Size, SHA256: f.SHA256,
			SHA256Before: f.SHA256Before, Diff: f.Diff, DiffLeftOut: f.DiffLeftOut, Content: f.Content}
	}
	return out
}

// Applied is what apply job j did, once it has ended: from the record by
// its pointer, or from its state and result for a job from before 0.5 or
// one that ended with no finish (its runner stopped answering). nil while
// it has not ended.
func Applied(rd Finder, j queue.Job) (*event.Applied, error) {
	if j.Ended == nil {
		return nil, nil
	}
	res, err := queue.ReadResult(j.Result)
	if err != nil || res.AppliedEvent == "" {
		return AppliedOf(j, res), nil
	}
	e, ok, err := rd.EventByID(j.Session, j.Links.AppliesTurn, res.AppliedEvent)
	switch {
	case err != nil:
		return nil, err
	case !ok || (e.Kind != event.WorkspaceApplied && e.Kind != event.TurnApplied) || e.Applied == nil:
		return nil, ErrOutcomeMissing
	}
	return e.Applied, nil
}
