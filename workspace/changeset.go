package workspace

import (
	"errors"
	"sort"
)

// Changeset is what a session's copy holds at one checkpoint that differs
// from the copy's base: each such file as the base held it and as the
// checkpoint holds it. The runner makes one at the end of each turn and
// keeps it in the control plane's blob store; an apply compares two of the
// same session (Between), so it needs neither the copy nor its runner.
type Changeset struct {
	// Space: the session's copy, by its id on its runner. Two changesets
	// can be compared only when they name the same space.
	Space string `json:"space"`
	// Checkpoint: the checkpoint it describes, by name.
	Checkpoint string `json:"checkpoint"`
	// Snapshot: the base's snapshot id, when every file of the base was
	// hashed; empty on the local fast path, which does not hash the base.
	Snapshot string `json:"snapshot,omitempty"`
	// BaseTaken: when the copy began reading the person's folder for its
	// base, in Unix nanoseconds; 0 when not known. A base file recorded
	// without a hash is as the folder held it then, so the folder side takes
	// a file as that one, without reading it, only when Keeps says so at
	// this time: its change time is older, which no one can set back.
	BaseTaken int64 `json:"base_taken,omitempty"`
	// Files, sorted by path.
	Files []FileChange `json:"files"`
	// Truncated: the copy had more files than a checkpoint holds, so the
	// changeset cannot be applied.
	Truncated bool `json:"truncated,omitempty"`
}

// FileChange is one file of a Changeset. Base nil: the base did not hold it;
// Now nil: the checkpoint does not.
type FileChange struct {
	Path string `json:"path"`
	Base *File  `json:"base,omitempty"`
	Now  *File  `json:"now,omitempty"`
}

// Step is one file an apply changes: the folder must hold From (nil: no file
// there), or already To, and it is made To (nil: removed).
type Step struct {
	Path     string
	From, To *File
}

// ErrNotComparable: two changesets of different copies.
var ErrNotComparable = errors.New("workspace: the changesets are of different copies")

// Between is what turns the folder from as at from into as at to: every
// file whose state differs, sorted by path. A nil from is the base itself.
// Both must be of the same copy, and to must not be truncated. A path
// through a .git (InDotGit) is never a step, whatever a changeset names: an
// apply writes and removes the work only, never a repository's own files.
func Between(from, to *Changeset) ([]Step, error) {
	if to == nil || (from != nil && from.Space != to.Space) {
		return nil, ErrNotComparable
	}
	type pair struct{ from, to *File }
	states := map[string]*pair{}
	if from != nil {
		for _, f := range from.Files {
			// A path only from changed: to holds it as the base did.
			states[f.Path] = &pair{from: f.Now, to: f.Base}
		}
	}
	for _, f := range to.Files {
		p, ok := states[f.Path]
		if !ok {
			// A path only to changed: from holds it as the base did.
			states[f.Path] = &pair{from: f.Base, to: f.Now}
			continue
		}
		p.to = f.Now
	}
	var out []Step
	for path, p := range states {
		if SameFile(p.from, p.to) || InDotGit(path) {
			continue
		}
		out = append(out, Step{Path: path, From: p.from, To: p.to})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// Overlay is base with every file that going from from to to changes held as
// to holds it: the changeset of a folder that base describes, after an apply
// went from from to to into it. A nil base or from is the copy's base; to is
// never nil (ErrNotComparable). All of them must be of the same copy. The writes are an apply's steps
// (Between), so a file the apply left alone stays as base has it. A file
// that ends as the copy's base had it is not listed, as a checkpoint's
// changeset never lists one. Only base's Space, Snapshot and BaseTaken
// carry over (to's when base is nil); Checkpoint is empty, for no
// checkpoint holds the folder as it is now.
func Overlay(base, from, to *Changeset) (*Changeset, error) {
	steps, err := Between(from, to)
	if err != nil {
		return nil, err
	}
	if base != nil && to != nil && base.Space != to.Space {
		return nil, ErrNotComparable
	}
	// What the copy's base held at each path a changeset names, which every
	// changeset of the copy agrees on.
	baseOf := map[string]*File{}
	for _, cs := range []*Changeset{to, from, base} {
		if cs == nil {
			continue
		}
		for _, f := range cs.Files {
			baseOf[f.Path] = f.Base
		}
	}
	held := map[string]FileChange{}
	out := &Changeset{Space: to.Space, Snapshot: to.Snapshot, BaseTaken: to.BaseTaken,
		Truncated: to.Truncated || (from != nil && from.Truncated) || (base != nil && base.Truncated)}
	if base != nil {
		out.Space, out.Snapshot, out.BaseTaken = base.Space, base.Snapshot, base.BaseTaken
		for _, f := range base.Files {
			held[f.Path] = f
		}
	}
	for _, st := range steps {
		held[st.Path] = FileChange{Path: st.Path, Base: baseOf[st.Path], Now: st.To}
	}
	for _, f := range held {
		if !SameFile(f.Base, f.Now) {
			out.Files = append(out.Files, f)
		}
	}
	sort.Slice(out.Files, func(i, j int) bool { return out.Files[i].Path < out.Files[j].Path })
	return out, nil
}

// SameFile says a and b are the same file state: both absent, or the same
// content and mode, as a checkpoint diff compares them.
func SameFile(a, b *File) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Hash == b.Hash && a.Mode == b.Mode
}
