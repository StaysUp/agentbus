// Package applied is a workspace's applied state: which of its turns are
// appliable, how far a successful apply has gone, and what the person's folder
// holds. The record is its one owner (his call, 2026-11-24): the store reads a
// workspace's events in order and folds them here (Fold), and both the API and
// the queue read the State that comes out. The queue keeps no copy of it.
//
// It uses nothing of the module, so the queue, whose types the folder side
// uses, can hold a State without reaching the record.
package applied

import (
	"slices"
	"sort"
	"time"
)

// State is a workspace's applied state.
type State struct {
	// Turns are the workspace's appliable turns in the order they ended: every
	// turn that recorded a changeset, other than one a discard dropped or an
	// update folded into its merge.
	Turns []AppliableTurn
	// Unrecorded are copy turns whose work has no complete changeset yet:
	// recording failed, or the turn started and never reported its changes.
	// Their work still needs the copy: applying an earlier turn cannot
	// settle it. A later full changeset or a successful discard resolves it.
	Unrecorded []string
	// Mark is the index in Turns of the furthest turn a successful apply went
	// up to; -1 when none of them was applied.
	Mark int
	// AppliedTurn is the turn the latest successful apply went up to, and
	// AppliedTo the changeset it wrote: what the folder holds. Applied is false
	// when no apply succeeded.
	AppliedTurn, AppliedTo string
	Applied                bool
	// Update is the latest clean update when no successful apply or discard
	// came after it, so it still sets the folder's baseline. Nil otherwise.
	Update *UpdateInForce
	// Markers: a merge left conflict markers in the copy after the latest
	// successful apply or discard, so an apply checks the files it writes.
	// It holds while any update in markedBy is unresolved.
	Markers bool
	// Left are the paths an update's write left as they were, after the
	// latest successful apply or discard, each with what it held then: an
	// apply refuses one that still holds it (LeftFile).
	Left []LeftFile
	// DiscardedAt is when the latest apply-or-discard was a discard; nil when
	// it was an apply (of any result), or there was neither.
	DiscardedAt *time.Time
	// ClosedAt is the latest close while no later turn has started.
	ClosedAt *time.Time

	markedBy        []string          // the updates (UpdateInForce.ID) whose markers no apply resolved yet
	changed         map[string]bool   // every turn that recorded a changeset, dropped or folded too
	turnCheckpoint  map[string]string // changeset -> the newest turn's end checkpoint
	mergeCheckpoint map[string]string // changeset -> the newest update's checkpoint of it
	// files is each turn's count of changed files, when it was whole (Fold.Files).
	files map[string]int
	// started are the turns that started on the copy since it was last
	// discarded or closed (Fold.Started); startedUnknown, that a snapshot
	// was restored since, which names none.
	started        []string
	startedUnknown bool
}

// LeftFile is one path an update's write did not make as its merge has it:
// a folder was in the way, it is a nested repository, it changed after the
// update saved the copy, or what it held was replaced and kept. Hash is what
// the path held when the write left it, as a changeset names a file's
// content; empty when it held no file. The copy at that path is then not the
// merge's, so an apply would write the difference into the person's folder as
// the session's own work. It is unresolved while the copy still holds Hash
// there: a turn that changes the path resolves it.
type LeftFile struct {
	Path string `json:"path" doc:"The path, from the copy's top."`
	Hash string `json:"sha256,omitempty" doc:"What the path held when the update left it: the SHA-256 of a file's content, as a changeset names it. Absent when it held no file."`
	// Update is the update that left it (UpdateInForce.ID), set by the fold:
	// an apply resolves the entry of the update it was planned against, never
	// a later update's entry for the same path and content.
	Update string `json:"update,omitempty" doc:"The update that left the path: its merged checkpoint. Absent on a record written before 0.6.10."`
}

// Against is what an apply was planned against (State.Against): the update
// in force, the updates whose conflict markers were unresolved, and the
// paths updates left. The apply job and its workspace.applied carry it, and
// a successful apply resolves only these. An update recorded after the plan,
// by a turn that ran meanwhile, still stands after the apply, with its
// markers and its paths.
type Against struct {
	Update  string     `json:"update,omitempty" doc:"The update in force when the apply was planned (its merged checkpoint), absent when none was."`
	Markers []string   `json:"markers,omitempty" doc:"The updates whose conflict markers were unresolved when the apply was planned."`
	Left    []LeftFile `json:"left,omitempty" doc:"The paths updates left as they were when the apply was planned, each with what it held then and the update that left it."`
}

// AppliableTurn is one appliable turn: its changeset and its end checkpoint.
type AppliableTurn struct {
	Turn       string `json:"turn" doc:"The turn."`
	Changeset  string `json:"changeset" doc:"The copy at the turn's end, from its base: what an apply up to the turn writes, unless the turn heads an update in force, whose merge it writes then."`
	Checkpoint string `json:"checkpoint,omitempty" doc:"The copy's checkpoint at the turn's end."`
}

// UpdateInForce is a clean update: until the next apply the folder holds From, and an
// apply up to HeadTurn writes To. TheirsCheckpoint and MergedCheckpoint are the
// copy's checkpoints of From and To.
type UpdateInForce struct {
	From             string `json:"from" doc:"The folder as the update read it: the next apply's baseline."`
	To               string `json:"to" doc:"The merge: what an apply up to head_turn writes."`
	HeadTurn         string `json:"head_turn,omitempty" doc:"The latest unapplied turn when the update ran."`
	TheirsCheckpoint string `json:"theirs_checkpoint,omitempty" doc:"The copy's checkpoint of from."`
	MergedCheckpoint string `json:"merged_checkpoint,omitempty" doc:"The copy's checkpoint of to."`
}

// ID is the update's own name, one per merge: its merged checkpoint, else,
// on a record that kept none, the merge's changeset.
func (u UpdateInForce) ID() string {
	if u.MergedCheckpoint != "" {
		return u.MergedCheckpoint
	}
	return u.To
}

// Against is what an apply planned now is planned against.
func (s State) Against() Against {
	a := Against{Markers: slices.Clone(s.markedBy), Left: slices.Clone(s.Left)}
	if s.Update != nil {
		a.Update = s.Update.ID()
	}
	return a
}

// Head is the latest appliable turn, "" when there is none.
func (s State) Head() string {
	if len(s.Turns) == 0 {
		return ""
	}
	return s.Turns[len(s.Turns)-1].Turn
}

// Settled reports whether nothing in the workspace waits on the person: every
// appliable turn is at or before the mark of a successful apply (none at all,
// after a discard or with no changes), and no update or conflict markers wait
// for the next apply, and no turn's work remains unrecorded in the copy.
// A copy is put away only when its state is settled.
func (s State) Settled() bool {
	return s.Mark == len(s.Turns)-1 && s.Update == nil && !s.Markers && len(s.Unrecorded) == 0
}

// NothingToApply reports whether the copy is known to hold nothing an apply would
// write: no update or conflict markers wait, and every turn that started on
// it since it was last discarded or closed was applied, or recorded a whole
// count of zero changed files (Files). A turn that ended with no count (it
// failed, its runner was lost, its changes were refused) may have left work,
// so it is not empty, though it may be settled. So is a copy whose state was
// restored from a snapshot, which names no turn's start. Only an asked
// workspace is put away on it (queue.putAwayWhy).
func (s State) NothingToApply() bool {
	if s.Update != nil || s.Markers || s.startedUnknown || len(s.Unrecorded) != 0 {
		return false
	}
	for _, t := range s.started {
		if i := s.Index(t); i >= 0 && i <= s.Mark {
			continue
		}
		if n, ok := s.files[t]; !ok || n != 0 {
			return false
		}
	}
	return true
}

// Index is turn's place in Turns, -1 when it is not appliable.
func (s State) Index(turn string) int {
	for i, t := range s.Turns {
		if t.Turn == turn {
			return i
		}
	}
	return -1
}

// Changed reports whether turn recorded a changeset, appliable now or not (a
// discard may have dropped it, an update folded it).
func (s State) Changed(turn string) bool { return s.changed[turn] }

// CheckpointOf is the copy checkpoint whose content is changeset cs: the
// newest turn that ended with it, else the newest update that read (from) or
// merged (to) it. "" for an empty cs (the copy's base) or one never recorded.
func (s State) CheckpointOf(cs string) string {
	if cs == "" {
		return ""
	}
	if cp, ok := s.turnCheckpoint[cs]; ok {
		return cp
	}
	return s.mergeCheckpoint[cs]
}

// Fold builds a State from a workspace's outcomes, given in the record's
// order. The zero Fold is ready to use.
type Fold struct {
	s       State
	turns   []AppliableTurn
	applied []string // the turns successful applies went up to
	gone    map[string]bool
}

func (f *Fold) init() {
	if f.gone == nil {
		f.s.Mark = -1
		f.gone = map[string]bool{}
		f.s.changed = map[string]bool{}
		f.s.files = map[string]int{}
		f.s.turnCheckpoint = map[string]string{}
		f.s.mergeCheckpoint = map[string]string{}
	}
}

// Changed is a turn that ended with changeset (its copy from base, "" when it
// could not be kept) at checkpoint. A turn without a changeset is not
// appliable. A turn given again is the same turn. A kept changeset is the
// whole copy from its base, so it includes earlier unrecorded work.
func (f *Fold) Changed(turn, changeset, checkpoint string) {
	f.init()
	f.Opened()
	if changeset == "" || f.s.changed[turn] {
		return
	}
	f.s.Unrecorded = nil
	f.turns = append(f.turns, AppliableTurn{Turn: turn, Changeset: changeset, Checkpoint: checkpoint})
	f.s.turnCheckpoint[changeset] = checkpoint
	f.s.changed[turn] = true
}

// Files records how many files turn changed from its start to its end, as its
// turn.changed counted them, when the list was whole. A turn never given
// here counts as changing files.
func (f *Fold) Files(turn string, n int) {
	f.init()
	f.s.files[turn] = n
}

// Started records turn starting on the copy (Opened), so NothingToApply asks for its
// count of changed files.
func (f *Fold) Started(turn string) {
	f.init()
	f.Opened()
	if turn != "" && !slices.Contains(f.s.started, turn) {
		f.s.started = append(f.s.started, turn)
	}
}

// NotKept records work still in the copy but absent from any changeset. A
// bare or Direct turn is not evidence of such work; the caller must establish
// an unresolved Copy turn from the record. Repeating it adds no second entry.
func (f *Fold) NotKept(turn string) {
	f.init()
	if !f.s.changed[turn] && !slices.Contains(f.s.Unrecorded, turn) {
		f.s.Unrecorded = append(slices.Clone(f.s.Unrecorded), turn)
	}
}

// Opened records a turn starting on the copy, including one with no changes.
func (f *Fold) Opened() {
	f.s.ClosedAt = nil
}

// Closed removes the copy's entire apply and update state. The record stays,
// but no checkpoint of the removed copy can be a later baseline.
func (f *Fold) Closed(when time.Time) {
	*f = Fold{}
	f.init()
	f.s.ClosedAt = &when
}

// Applied is an apply up to turn that ended: ok when it wrote the folder, up
// to changeset to. Any apply ends a discard's standing; only a successful one
// moves the folder. A successful one resolves what it was planned against
// (against) and nothing else: an update recorded after the plan, by a turn
// that ran meanwhile, stays in force with its markers and the paths it left.
// A nil against is an apply recorded before 0.6.10, which resolved all.
func (f *Fold) Applied(turn, to string, ok bool, against *Against) {
	f.init()
	f.s.DiscardedAt = nil
	if !ok {
		return
	}
	f.s.AppliedTurn, f.s.AppliedTo, f.s.Applied = turn, to, true
	f.applied = append(f.applied, turn)
	if against == nil {
		f.s.Update, f.s.Left = nil, nil
		f.markers(nil)
		return
	}
	if f.s.Update != nil && f.s.Update.ID() == against.Update {
		f.s.Update = nil
	}
	var marked []string
	for _, u := range f.s.markedBy {
		if !slices.Contains(against.Markers, u) {
			marked = append(marked, u)
		}
	}
	f.markers(marked)
	var left []LeftFile
	for _, l := range f.s.Left {
		if !slices.Contains(against.Left, l) {
			left = append(left, l)
		}
	}
	f.s.Left = left
}

// Discarded is a discard at when that dropped the turns dropped.
func (f *Fold) Discarded(when time.Time, dropped []string) {
	f.init()
	f.s.DiscardedAt = &when
	// A discard resets the copy to its base: no earlier turn's work is left.
	f.s.started, f.s.startedUnknown = nil, false
	for _, t := range dropped {
		f.gone[t] = true
	}
	f.s.Update, f.s.Left = nil, nil
	f.s.Unrecorded = nil
	f.markers(nil)
}

// markers sets the updates whose conflict markers are unresolved.
func (f *Fold) markers(by []string) {
	f.s.markedBy = by
	f.s.Markers = len(by) > 0
}

// Updated is a clean update u that folded the turns folded into its merge,
// left conflict markers when markers, and left the paths left as they were
// (a running turn's update). A path a later update left again holds what
// that one left. A conflicting update changed nothing and is not given.
func (f *Fold) Updated(u UpdateInForce, folded []string, markers bool, left []LeftFile) {
	f.init()
	for _, t := range folded {
		f.gone[t] = true
	}
	f.s.Update = &u
	f.s.mergeCheckpoint[u.To] = u.MergedCheckpoint
	if u.From != u.To {
		f.s.mergeCheckpoint[u.From] = u.TheirsCheckpoint
	}
	if markers {
		f.markers(append(slices.Clone(f.s.markedBy), u.ID()))
	}
	for _, l := range left {
		l.Update = u.ID()
		kept := f.s.Left[:0:0]
		for _, x := range f.s.Left {
			if x.Path != l.Path {
				kept = append(kept, x)
			}
		}
		f.s.Left = append(kept, l)
	}
}

// State is the state the outcomes given so far add up to.
func (f *Fold) State() State {
	f.init()
	s := f.s
	s.Turns = nil
	for _, t := range f.turns {
		if !f.gone[t.Turn] {
			s.Turns = append(s.Turns, t)
		}
	}
	for _, t := range f.applied {
		s.Mark = max(s.Mark, s.Index(t))
	}
	return s
}

// AppliedSnapshot is a State as the record keeps it (workspace.snapshot): what a
// workspace's outcomes added up to when control took it. A fold that meets
// one starts again from it (Restore), retaining unrecorded work that a
// legacy snapshot could not describe. Control writes one, once, for a
// workspace whose record predates 0.6.6, by replaying its old job rows
// through the same fold.
type AppliedSnapshot struct {
	Turns       []AppliableTurn `json:"turns" doc:"The appliable turns, in the order they ended."`
	Unrecorded  []string        `json:"unrecorded,omitzero" doc:"Turns whose work still needs the copy. Empty when no such work remains. Absent on a legacy snapshot."`
	Mark        int             `json:"mark" doc:"The index in turns of the furthest turn a successful apply went up to; -1 when none was."`
	AppliedTurn string          `json:"applied_turn,omitempty" doc:"The turn the latest successful apply went up to."`
	AppliedTo   string          `json:"applied_to,omitempty" doc:"The changeset the latest successful apply wrote: what the folder holds."`
	Applied     bool            `json:"applied" doc:"An apply succeeded."`
	Update      *UpdateInForce  `json:"update,omitempty" doc:"The clean update setting the folder's baseline, when no successful apply or discard came after it."`
	Markers     bool            `json:"markers,omitempty" doc:"A merge left conflict markers in the copy since the latest successful apply or discard."`
	MarkedBy    []string        `json:"marked_by,omitempty" doc:"The updates (their merged checkpoints) whose conflict markers no apply resolved yet. Absent on a snapshot written before 0.6.10."`
	Left        []LeftFile      `json:"left,omitempty" doc:"The paths an update left as they were since the latest successful apply or discard: an apply refuses one that still holds what it held then."`
	DiscardedAt *time.Time      `json:"discarded_at,omitempty" doc:"When the latest apply-or-discard was a discard."`
	ClosedAt    *time.Time      `json:"closed_at,omitempty" doc:"When the copy was closed, until a later turn starts."`
	Changed     []string        `json:"changed" doc:"Every turn that recorded a changeset, dropped or folded ones too."`
	// TurnCheckpoints and MergeCheckpoints map a changeset to the copy
	// checkpoint holding it, from turns and from updates.
	TurnCheckpoints  map[string]string `json:"turn_checkpoints" doc:"Each turn's changeset and the checkpoint the turn ended with."`
	MergeCheckpoints map[string]string `json:"merge_checkpoints" doc:"Each update's from and to changesets and the copy's checkpoints of them."`
}

// Snapshot is s as the record keeps it.
func (s State) Snapshot() AppliedSnapshot {
	sn := AppliedSnapshot{Turns: s.Turns, Mark: s.Mark, AppliedTurn: s.AppliedTurn, AppliedTo: s.AppliedTo, Applied: s.Applied,
		Update: s.Update, Markers: s.Markers, MarkedBy: s.markedBy, Left: s.Left, DiscardedAt: s.DiscardedAt, ClosedAt: s.ClosedAt, Changed: []string{},
		TurnCheckpoints: s.turnCheckpoint, MergeCheckpoints: s.mergeCheckpoint, Unrecorded: append([]string{}, s.Unrecorded...)}
	if sn.Turns == nil {
		sn.Turns = []AppliableTurn{}
	}
	for t := range s.changed {
		sn.Changed = append(sn.Changed, t)
	}
	sort.Strings(sn.Changed)
	return sn
}

// Restore starts the fold again from sn: every outcome given before stands
// replaced by it, except unresolved evidence of changes a legacy snapshot
// could not represent. Later outcomes fold on top.
func (f *Fold) Restore(sn AppliedSnapshot) {
	before := f.s.Unrecorded
	*f = Fold{}
	f.init()
	// A snapshot names no turn's start, so what its turns left is unknown.
	f.s.startedUnknown = true
	f.turns = append(f.turns, sn.Turns...)
	f.s.Unrecorded = slices.Clone(sn.Unrecorded)
	if sn.Mark >= 0 && sn.Mark < len(sn.Turns) {
		f.applied = []string{sn.Turns[sn.Mark].Turn}
	}
	f.s.AppliedTurn, f.s.AppliedTo, f.s.Applied = sn.AppliedTurn, sn.AppliedTo, sn.Applied
	f.s.Update, f.s.DiscardedAt = sn.Update, sn.DiscardedAt
	switch {
	case len(sn.MarkedBy) > 0:
		f.markers(slices.Clone(sn.MarkedBy))
	case sn.Markers:
		// A snapshot before 0.6.10 names no update: the markers stand as
		// one, which an apply planned from here resolves.
		f.markers([]string{""})
	}
	f.s.Left = append([]LeftFile(nil), sn.Left...)
	f.s.ClosedAt = sn.ClosedAt
	for _, t := range sn.Changed {
		f.s.changed[t] = true
	}
	for _, t := range sn.Turns {
		f.s.changed[t.Turn] = true
	}
	if sn.Unrecorded == nil && sn.ClosedAt == nil {
		// A missing list cannot prove the copy clean. NotKept skips turns
		// whose complete changeset the snapshot recovered from a job row.
		for _, t := range before {
			f.NotKept(t)
		}
	}
	for k, v := range sn.TurnCheckpoints {
		f.s.turnCheckpoint[k] = v
	}
	for k, v := range sn.MergeCheckpoints {
		f.s.mergeCheckpoint[k] = v
	}
}

// Empty is the state of a workspace with no outcomes.
func Empty() State {
	var f Fold
	return f.State()
}
