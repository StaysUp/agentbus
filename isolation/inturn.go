package isolation

// A running turn's own update (plans/DESIGN_one_writer.md, section 1). One
// writer per copy: while a turn runs in a copy only that turn writes there,
// and AgentBus writes the folder's changes in only when the agent asks, at a
// moment it waits on a model call. Processes the agent started may still
// run then, so two rules hold for every update:
//
// One write, path by path, never over a change. The copy as it stands is
// committed first (ours, O), under a fresh id each attempt. The person's
// folder is committed (theirs, T) and the three merged in a throwaway index
// (gitupdate.go), conflicts as git's markers: the merge M, parents O and T.
// Then each path the merge changes is settled (updateWriter.settle). No
// file is ever written over in place, a link neither: the new file is made
// in a staging folder outside the copy and put in place by an atomic swap
// (swap.go), and the
// file the swap displaced is then looked at, its exact mode too. As O saved
// it, it goes. Anything else was written since the save: its content goes
// into the copy's private git, in the update's record, before the displaced
// file is removed, and the runner gives it to the agent in its note
// (KeptContent), which never names the private git. It never becomes a
// file of the copy, so no apply can carry it into the person's folder, and
// a stop cannot lose it. A path already found changed is not replaced by M's
// file: when both are text they are joined, with conflict markers where
// they meet, under the labels an apply refuses a file for. A path the
// merge does not change is never touched. Every step goes through an
// os.Root of the copy and acts on names inside one open folder, so none
// follows a link out of it. A disk without the swap gets no update
// (ErrNoSwap). Whatever stops the write (a failure, the runner itself),
// the same write finishes it later: it only ever goes forward.
//
// Two limits, accepted and stated in the tool's description. The agent
// chooses when to ask for an update, and is told to stop its background
// processes first. An update expects no other process of the turn to
// change files while it runs: one that removes, renames or re-modes a path
// at the very moment of its swap can have that change undone or left
// unnamed. And, as with git checkout and every editor, a process that
// holds a file open keeps writing to the file it opened: once that file is
// replaced and looked at, a later write through the open handle reaches
// neither the copy nor the record. Nothing of AgentBus's own is ever a
// file of the copy.
//
// What a merge did is in the copy's private git before anything acts on
// it. A record of the merge (its three checkpoints and its conflict-marker
// list) is written in the ref transaction that makes the merge, before any
// file of the copy is written; the files left for a look are added to it
// when the write is done. The turn's end reads the records back from
// there (UpdatesBetween), so a runner that restarts loses nothing of a
// merge.
//
// No branch is checked out and the agent's own repository is never touched:
// the private git lives outside the copy.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/staysup/agentbus/workspace"
)

// updateRefs holds the records of running turns' updates, one ref each,
// named by the update's id and pointing at the record's JSON. keptRefs
// hold the content an update kept (Kept), one ref each under the update's
// id, so git never drops it.
const (
	updateRefs = "refs/agentbus/updates/"
	keptRefs   = "refs/agentbus/kept/"
)

// Kept is what a path held when an update's write replaced it, where that
// was not what the update had saved: content written at the last moment by
// a process the agent started. It is a blob of the copy's private git, never
// a file of the copy.
type Kept struct {
	// Path is the path that held it.
	Path string `json:"path"`
	// Blob is git's id of the content; of a link, its target.
	Blob string `json:"blob"`
	// Link says it was a link. Mode is a file's exact mode, as "0644".
	Link bool   `json:"link,omitempty"`
	Mode string `json:"mode,omitempty"`
}

// KeptContent is what k holds, read from s's private git: the content of
// the file, or a link's target. The runner gives it to the agent in words;
// the agent is never shown where it is kept.
func KeptContent(s *Space, k Kept) ([]byte, error) {
	if len(k.Blob) < 40 || strings.Trim(k.Blob, "0123456789abcdef") != "" {
		return nil, errGit
	}
	unlock := lock(s)
	defer unlock()
	return s.shadowGit(context.Background(), "cat-file", "blob", k.Blob)
}

// Update is the record of one update a turn's agent asked for, as the
// copy's private git keeps it.
type Update struct {
	// ID is the update's own id, fresh for each attempt.
	ID string `json:"id"`
	// Ours is the checkpoint of the copy as the update saved it, Theirs the
	// person's folder as it read it (the new baseline an apply writes
	// against), Merged the merge of the two.
	Ours   string `json:"ours"`
	Theirs string `json:"theirs"`
	Merged string `json:"merged"`
	// Unresolved are the files left holding conflict markers, or left as
	// they were for a look, sorted: the merge's own conflicts, and Left.
	Unresolved []string `json:"unresolved,omitempty"`
	// Left, once Written: the files changed after the update saved the copy,
	// which the write did not write over, sorted.
	Left []string `json:"left,omitempty"`
	// LeftAs: for each path of Left, what it held when the write left it,
	// saved as the write leaves it (noteLeft), so a write that stops keeps
	// it, as a changeset names a file's content (the SHA-256 of
	// its bytes; of a link, of workspace.LinkContent); "" when it held no
	// file. The turn's end carries it, and an apply refuses a path the copy
	// still holds so: a turn that changes the path resolves it.
	LeftAs map[string]string `json:"left_as,omitempty"`
	// Kept is the content the write kept, written here before the file that
	// held it is removed, by path. Each path is in Left once Written.
	Kept []Kept `json:"kept,omitempty"`
	// Written: the copy holds the merge, but for Left.
	Written bool `json:"written,omitempty"`
}

// newUpdateID is a fresh id for one attempt at an update.
func newUpdateID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// updateInTurn is UpdateInTurn for a copy with a private git. base is the
// checkpoint the folder last matched ("" for Base). An update left part way
// is finished first.
func (s *Space) updateInTurn(ctx context.Context, base string, folders FolderPaths) (UpdateResult, error) {
	id, err := newUpdateID()
	if err != nil {
		return UpdateResult{}, err
	}
	// Before anything is saved or merged: where files cannot be swapped into
	// the copy in one step there is no update, never an unsafe one.
	if err := canSwap(s, id); err != nil {
		return UpdateResult{}, err
	}
	// An earlier update left part way is finished first. Its record goes
	// with whatever this call answers, an error too, so the agent is told
	// what that merge did by the call that finished it.
	fin, err := s.finishUpdates(ctx)
	if err != nil {
		return UpdateResult{Finished: fin}, err
	}
	// The copy as it stands, under this attempt's own name: an earlier
	// attempt's save is never taken for it.
	ours, err := s.gitCheckpoint(ctx, "update."+id+".ours")
	if err != nil {
		return UpdateResult{Finished: fin}, err
	}
	unlock := lock(s)
	defer unlock()
	res, err := s.mergeFolder(ctx, base, folders, true, id)
	res.Finished = fin
	if err != nil {
		return UpdateResult{Finished: fin}, err
	}
	res.Ours = ours.Name
	return res, nil
}

// pruneUpdates removes the record of every update whose checkpoints a
// discard drops, so none is ever finished or reported: gone names the
// checkpoints the discard is about to remove, and those already removed count
// too. It runs before the discard removes them, so a failure here leaves every
// checkpoint in place and the discard can be tried again whole. What a
// dropped update staged or kept goes with it, also when no record is left:
// an earlier prune may have stopped after the last record. The caller holds
// lock(s).
func (s *Space) pruneUpdates(ctx context.Context, gone map[string]bool) error {
	out, err := s.shadowGit(ctx, "for-each-ref", "--format=%(refname)", updateRefs)
	if err != nil {
		return err
	}
	refs := strings.Fields(string(out))
	active, err := s.updatesExcept(ctx, gone)
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, u := range active {
		keep[updateRefs+u.ID] = true
	}
	for _, ref := range refs {
		if !keep[ref] {
			if _, err := s.shadowGit(ctx, "update-ref", "-d", ref); err != nil {
				return err
			}
		}
	}
	// What a dropped update staged goes with it: the discard has reset the
	// copy, so nothing there waits for it.
	if staged, err := os.ReadDir(s.updateStageDir()); err == nil {
		for _, e := range staged {
			_, id, _ := strings.Cut(e.Name(), ".")
			if !keep[updateRefs+id] {
				os.RemoveAll(filepath.Join(s.updateStageDir(), e.Name()))
			}
		}
	}
	// What a dropped update kept goes with it.
	out, err = s.shadowGit(ctx, "for-each-ref", "--format=%(refname)", keptRefs)
	if err != nil {
		return err
	}
	for _, ref := range strings.Fields(string(out)) {
		id, _, _ := strings.Cut(strings.TrimPrefix(ref, keptRefs), "/")
		if !keep[updateRefs+id] {
			if _, err := s.shadowGit(ctx, "update-ref", "-d", ref); err != nil {
				return err
			}
		}
	}
	return nil
}

// saveUpdate writes u's record as a blob and answers the ref line that
// points the update's ref at it, for an update-ref transaction.
func (s *Space) saveUpdate(ctx context.Context, u Update) (string, error) {
	b, err := json.Marshal(u)
	if err != nil {
		return "", err
	}
	id, err := s.writeBlob(ctx, b)
	if err != nil {
		return "", err
	}
	return "update " + updateRefs + u.ID + " " + id + "\n", nil
}

// writeBlob puts content in the private git as a blob and answers its id.
func (s *Space) writeBlob(ctx context.Context, content []byte) (string, error) {
	cmd := privateGit(ctx, append(s.gitBaseArgs(), "hash-object", "-w", "--stdin")...)
	cmd.Dir, cmd.Env, cmd.Stdin = s.noWork(), sealedGitEnv(), bytes.NewReader(content)
	out, err := cmd.Output()
	if err != nil {
		return "", gitErr(ctx)
	}
	return strings.TrimSpace(string(out)), nil
}

// updates are the records of the copy's updates whose three checkpoints
// are all active, in the order of their merges. The caller holds lock(s).
func (s *Space) updates(ctx context.Context) ([]Update, error) {
	return s.updatesExcept(ctx, nil)
}

// updatesExcept is updates, as if the checkpoints in gone were removed.
func (s *Space) updatesExcept(ctx context.Context, gone map[string]bool) ([]Update, error) {
	out, err := s.shadowGit(ctx, "for-each-ref", "--format=%(objectname)", updateRefs)
	if err != nil {
		return nil, err
	}
	ids := strings.Fields(string(out))
	if len(ids) == 0 {
		return nil, nil
	}
	list, err := s.shadowCheckpoints(ctx)
	if err != nil {
		return nil, err
	}
	seq := map[string]int{}
	for _, c := range list {
		seq[c.Name] = c.Seq
	}
	// A checkpoint is active while its ref is there (a discard removes the
	// refs it drops). Two names of one commit are both active, though the
	// list above holds one.
	refs, err := s.shadowGit(ctx, "for-each-ref", "--format=%(refname)", "refs/checkpoints/")
	if err != nil {
		return nil, err
	}
	active := map[string]bool{}
	for _, r := range strings.Fields(string(refs)) {
		if name := strings.TrimPrefix(r, "refs/checkpoints/"); !gone[name] {
			active[name] = true
		}
	}
	var us []Update
	for _, id := range ids {
		b, err := s.shadowGit(ctx, "cat-file", "blob", id)
		if err != nil {
			return nil, err
		}
		var u Update
		if json.Unmarshal(b, &u) != nil || u.ID == "" {
			return nil, errGit
		}
		// A merge's commit is its own (its message names it), so the list
		// holds it under its name.
		if _, m := seq[u.Merged]; m && !gone[u.Merged] && active[u.Ours] && active[u.Theirs] {
			us = append(us, u)
		}
	}
	sort.Slice(us, func(i, j int) bool { return seq[us[i].Merged] < seq[us[j].Merged] })
	return us, nil
}

// UpdatesBetween are the records of the updates made in s after checkpoint
// from, up to checkpoint to ("" for the latest), oldest first, read from
// the copy's private git: what a turn that started at from and ended at to
// took in from the person's folder. None for a copy with no private git.
func UpdatesBetween(s *Space, from, to string) ([]Update, error) {
	if !s.hasShadow() {
		return nil, nil
	}
	unlock := lock(s)
	defer unlock()
	ctx := context.Background()
	us, err := s.updates(ctx)
	if err != nil || len(us) == 0 {
		return nil, err
	}
	list, err := s.shadowCheckpoints(ctx)
	if err != nil {
		return nil, err
	}
	seq := map[string]int{}
	for _, c := range list {
		seq[c.Name] = c.Seq
	}
	lo, ok := seq[from]
	if !ok {
		return nil, ErrNoCheckpoint
	}
	hi := len(list)
	if to != "" {
		if hi, ok = seq[to]; !ok {
			return nil, ErrNoCheckpoint
		}
	}
	var out []Update
	for _, u := range us {
		if m := seq[u.Merged]; m > lo && m <= hi {
			out = append(out, u)
		}
	}
	return out, nil
}

// FinishUpdates finishes forward every update of s whose write is not done
// (one the runner stopped in, or whose write failed), and answers their
// records as they are now. Nothing when none is part way. The runner calls
// it when no agent writes in the copy: before a turn starts, and at its
// end before the end checkpoint. Every update calls it first.
func FinishUpdates(s *Space) ([]Update, error) {
	if !s.hasShadow() {
		return nil, nil
	}
	return s.finishUpdates(context.Background())
}

func (s *Space) finishUpdates(ctx context.Context) ([]Update, error) {
	unlock := lock(s)
	defer unlock()
	return s.finishUpdatesLocked(ctx)
}

func (s *Space) finishUpdatesLocked(ctx context.Context) ([]Update, error) {
	us, err := s.updates(ctx)
	if err != nil {
		return nil, err
	}
	var done []Update
	for _, u := range us {
		if u.Written {
			continue
		}
		if err := s.writeUpdate(ctx, &u); err != nil {
			return done, err
		}
		done = append(done, u)
	}
	return done, nil
}

// testStopWrite, in tests, is called before an update's write starts ("")
// and before each path it writes; an error stops the write there.
var testStopWrite func(path string) error

// treeEntry is one path of a commit's tree, or of the copy: its git mode
// and git's id of its content. Zero when the path is not there.
type treeEntry struct{ mode, sha string }

// writeUpdate writes u's merge into the copy, path by path, and records
// that it did: the one write of every update, and of every finish of one.
// The caller holds lock(s). It may run again over its own work: a path
// that holds what the merge has is done, and one it gave markers stays so.
func (s *Space) writeUpdate(ctx context.Context, u *Update) error {
	if testStopWrite != nil {
		if err := testStopWrite(""); err != nil {
			return err
		}
	}
	ours, err := s.revCommit(ctx, shadowRef(u.Ours))
	if err != nil {
		return err
	}
	merged, err := s.revCommit(ctx, shadowRef(u.Merged))
	if err != nil {
		return err
	}
	o, err := s.treeEntries(ctx, ours)
	if err != nil {
		return err
	}
	m, err := s.treeEntries(ctx, merged)
	if err != nil {
		return err
	}
	// The paths of the merge: those whose content or kind it changes, and
	// those whose exact mode (a bit git cannot store) it changes.
	set := map[string]bool{}
	for p, e := range m {
		if o[p] != e {
			set[p] = true
		}
	}
	for p := range o {
		if _, ok := m[p]; !ok {
			set[p] = true
		}
	}
	oModes, mModes := s.loadModesRaw(u.Ours), s.loadModesRaw(u.Merged)
	for p := range m {
		if oModes[p] != mModes[p] {
			set[p] = true
		}
	}
	var gone, there []string
	for p := range set {
		if _, ok := m[p]; ok {
			there = append(there, p)
		} else {
			gone = append(gone, p)
		}
	}
	sort.Strings(gone)
	sort.Strings(there)
	root, err := os.OpenRoot(s.Dir)
	if err != nil {
		return err
	}
	defer root.Close()
	sha256Repo := len(ours) == 64
	if err := os.MkdirAll(s.updateStageDir(), 0o700); err != nil {
		return err
	}
	stage, err := os.OpenRoot(s.updateStageDir())
	if err != nil {
		return err
	}
	defer stage.Close()
	stageDir, err := stage.Open(".")
	if err != nil {
		return err
	}
	defer stageDir.Close()
	wr := &updateWriter{s: s, ctx: ctx, root: root, stage: stage, stageDir: stageDir, u: u, id: u.ID, sha256: sha256Repo, left: map[string]bool{}}
	oPerm, mPerm := s.loadModes(u.Ours), s.loadModes(u.Merged)
	// What the merge removes goes first, so a name it reuses (a folder
	// where a file was, a name spelt in another case) is free.
	for _, p := range gone {
		if !plainParents(root, p) {
			continue // not there under folders of the copy: gone already
		}
		if err := wr.settleOrLeave(p, savedState(o[p], oPerm, p), fileState{}, nil); err != nil {
			return err
		}
		if err := wr.noteLeft(p); err != nil {
			return err
		}
		// Every time the write runs, not only when it moved the path
		// itself: a write stopped right after the move left the folders.
		pruneAbove(root, p)
	}
	// The files' content is read from git one blob at a time, each blob
	// once, and every path that holds it is written before the next is
	// read: memory holds one file's content, however many paths share it
	// and however many files the merge brings.
	var order []string
	byBlob := map[string][]string{}
	for _, p := range there {
		k := ""
		if regularMode(m[p].mode) {
			k = m[p].sha
		}
		if _, ok := byBlob[k]; !ok {
			order = append(order, k)
		}
		byBlob[k] = append(byBlob[k], p)
	}
	br, err := s.openBlobs(ctx)
	if err != nil {
		return err
	}
	defer br.close()
	for _, sha := range order {
		var content []byte
		if sha != "" {
			if content, err = br.read(sha); err != nil {
				return err
			}
		}
		for _, p := range byBlob[sha] {
			if testStopWrite != nil {
				if err := testStopWrite(p); err != nil {
					return err
				}
			}
			e := m[p]
			switch {
			case !regularMode(e.mode) && e.mode != "120000":
				wr.left[p] = true // a nested repository: not this write's to make
			case !plainParents(root, p):
				wr.left[p] = true // a folder above it is a link or a file now
			default:
				if err := wr.settleOrLeave(p, savedState(o[p], oPerm, p), savedState(e, mPerm, p), content); err != nil {
					return err
				}
			}
			if err := wr.noteLeft(p); err != nil {
				return err
			}
		}
	}
	// The paths left for a look: those found changed, and every path whose
	// content this write or an earlier, stopped one kept (the record has it).
	for _, k := range u.Kept {
		wr.left[k.Path] = true
	}
	u.Left = nil
	for p := range wr.left {
		u.Left = append(u.Left, p)
	}
	sort.Strings(u.Left)
	// What each left path held when the write left it, as noteLeft saved
	// it then, this write or an earlier, stopped one: never what it holds
	// now, which may be the agent's resolution of it.
	as := u.LeftAs
	u.LeftAs = nil
	for _, p := range u.Left {
		if u.LeftAs == nil {
			u.LeftAs = map[string]string{}
		}
		h, ok := as[p]
		if !ok {
			h = heldHash(root, p)
		}
		u.LeftAs[p] = h
	}
	u.Unresolved = sortedUnion(u.Unresolved, u.Left)
	u.Written = true
	line, err := s.saveUpdate(ctx, *u)
	if err != nil {
		return err
	}
	return s.shadowGitStdin(ctx, line, "update-ref", "--stdin")
}

// heldHash is what path p of the copy holds, as a changeset names a file's
// content; "" when it holds no file (nothing, a folder, or a path under a
// link or a file).
func heldHash(root *os.Root, p string) string {
	if !plainParents(root, p) {
		return ""
	}
	fp := filepath.FromSlash(p)
	fi, err := root.Lstat(fp)
	if err != nil {
		return ""
	}
	var content []byte
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		t, err := root.Readlink(fp)
		if err != nil {
			return ""
		}
		content = workspace.LinkContent(t)
	case fi.Mode().IsRegular():
		if content, err = root.ReadFile(fp); err != nil {
			return ""
		}
	default:
		return ""
	}
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// plainParents says every folder above p in the copy is a folder, or not
// there yet: none is a link or a file.
func plainParents(root *os.Root, p string) bool {
	for d := path.Dir(p); d != "."; d = path.Dir(d) {
		fi, err := root.Lstat(filepath.FromSlash(d))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || !fi.IsDir() {
			return false
		}
	}
	return true
}

// fileState is a path as a tree entry and, for a file, its exact mode: all
// of a path that a write could change. Zero when the path is not there.
type fileState struct {
	treeEntry
	perm fs.FileMode
}

// savedState is path p as a checkpoint has it: its tree entry e and, for a
// file, its exact mode, from the checkpoint's mode record (modes), else
// git's own.
func savedState(e treeEntry, modes map[string]fs.FileMode, p string) fileState {
	st := fileState{treeEntry: e}
	if regularMode(e.mode) {
		st.perm = gitDefault(e.mode)
		if pm, ok := modes[p]; ok {
			st.perm = pm
		}
	}
	return st
}

// workState is path p in the copy: its git mode, git's id of its content
// and, for a file, its exact mode; zero when it is not there; mode "other"
// for a folder or anything else that is neither a file nor a link. The
// mode is read from the open file the content is read from, so the two
// are one file's.
func workState(root *os.Root, p string, sha256Repo bool) (fileState, error) {
	fp := filepath.FromSlash(p)
	fi, err := root.Lstat(fp)
	if errors.Is(err, fs.ErrNotExist) {
		return fileState{}, nil
	}
	if err != nil {
		return fileState{}, err
	}
	other := fileState{treeEntry: treeEntry{mode: "other"}}
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		t, err := root.Readlink(fp)
		if err != nil {
			return other, nil // replaced since
		}
		return fileState{treeEntry: treeEntry{"120000", blobID([]byte(t), sha256Repo)}}, nil
	case fi.Mode().IsRegular():
		f, err := root.Open(fp)
		if err != nil {
			return other, nil // a link put there since, or unreadable
		}
		defer f.Close()
		ffi, err := f.Stat()
		if err != nil || !ffi.Mode().IsRegular() {
			return other, nil
		}
		content, err := io.ReadAll(f)
		if err != nil {
			return other, nil
		}
		// git's own rule: the owner's bit says executable.
		mode := "100644"
		if ffi.Mode()&0o100 != 0 {
			mode = "100755"
		}
		return fileState{treeEntry{mode, blobID(content, sha256Repo)}, ffi.Mode().Perm()}, nil
	}
	return other, nil
}

// blobID is git's id of content as a blob.
func blobID(content []byte, sha256Repo bool) string {
	h := sha1.New()
	if sha256Repo {
		h = sha256.New()
	}
	fmt.Fprintf(h, "blob %d\x00", len(content))
	h.Write(content)
	return hex.EncodeToString(h.Sum(nil))
}

// treeEntries is every path of commit's tree.
func (s *Space) treeEntries(ctx context.Context, commit string) (map[string]treeEntry, error) {
	out, err := s.shadowGit(ctx, "ls-tree", "-r", "-z", "--full-tree", commit)
	if err != nil {
		return nil, err
	}
	m := map[string]treeEntry{}
	for _, e := range strings.Split(string(out), "\x00") {
		// "<mode> <type> <sha>\t<path>"
		tab := strings.IndexByte(e, '\t')
		if tab < 0 {
			continue
		}
		f := strings.Fields(e[:tab])
		if len(f) == 3 {
			m[e[tab+1:]] = treeEntry{f[0], f[2]}
		}
	}
	return m, nil
}

// blobReader reads blobs of a copy's private git through one git process,
// one at a time: each read's content is all it holds.
type blobReader struct {
	ctx context.Context
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Reader
}

// openBlobs starts the private git's blob reader.
func (s *Space) openBlobs(ctx context.Context) (*blobReader, error) {
	cmd := privateGit(ctx, append(s.gitBaseArgs(), "cat-file", "--batch")...)
	cmd.Dir, cmd.Env = s.noWork(), sealedGitEnv()
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, errGit
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, errGit
	}
	if err := cmd.Start(); err != nil {
		return nil, gitErr(ctx)
	}
	return &blobReader{ctx: ctx, cmd: cmd, in: in, out: bufio.NewReader(out)}, nil
}

// read is the content of blob sha.
func (br *blobReader) read(sha string) ([]byte, error) {
	if _, err := io.WriteString(br.in, sha+"\n"); err != nil {
		return nil, gitErr(br.ctx)
	}
	// "<sha> blob <size>\n<content>\n"
	head, err := br.out.ReadString('\n')
	if err != nil {
		return nil, gitErr(br.ctx)
	}
	var got, kind string
	var size int
	if _, err := fmt.Sscanf(head, "%s %s %d", &got, &kind, &size); err != nil || kind != "blob" || got != sha {
		return nil, errGit
	}
	b := make([]byte, size+1)
	if _, err := io.ReadFull(br.out, b); err != nil {
		return nil, gitErr(br.ctx)
	}
	return b[:size], nil
}

// close ends the reader's git process.
func (br *blobReader) close() {
	br.in.Close()
	br.cmd.Wait()
}

// updateWriter writes one update's merge into the copy (writeUpdate).
type updateWriter struct {
	s    *Space
	ctx  context.Context
	root *os.Root
	// stage is the staging folder, outside the copy (swap.go), and
	// stageDir the same folder, open for the renames.
	stage    *os.Root
	stageDir *os.File
	u        *Update // the update's record: what is kept is written into it
	id       string
	sha256   bool
	// left are the paths changed since the copy was saved, never written
	// over.
	left map[string]bool
}

// swapRename is renameSwap; a test puts a disk without one in its place.
var swapRename = renameSwap

// testBeforeSwap, in tests, is called once a path's new file is staged,
// right before the one rename that puts it in place; an error
// stops the write there.
var testBeforeSwap func(path string) error

// errChangedAgain: a path changed kind again and again while it was
// written. The write stops, with nothing lost, and is finished later.
var errChangedAgain = errors.New("isolation: a path kept changing while an update was written")

// settle makes path p hold what the merge has (e; zero when the merge
// removes it), given what the save had (o), each with a file's exact mode.
// content is e's when it is a file.
//
// Nothing is ever written over in place, and no mode is set on a file in
// place. The new file is made in the staging folder, outside the copy,
// under a short name of this update's own (stageName), with its mode, and
// put in place by one rename that loses nothing: a swap
// when p is there (the file that was there is then under the other name),
// a place when it is not (refused if anything has appeared). What the swap
// displaced is looked at: as the save had it, content and mode, it goes;
// anything else was written since, by a process the agent started, and is
// kept in the update's record (keep). A removal is the same, one way: p is
// moved aside, looked at, and then goes or is kept.
//
// A path found changed before any of that, in content or in mode, is not
// replaced by the merge's file at all: when both are text they are joined,
// with conflict markers where they meet, and the joined file goes in by
// the same swap, with the mode the path has.
//
// A finish never goes on from where a write stopped. It runs all of this
// again, for every path of the merge, from the merge's record: a path that
// holds the merge's state is done, one that holds the save's is written,
// and only one that holds neither is left and named.
//
// Stopped anywhere, it runs again from the top: a file of this update's
// own name found in the staging folder is a new file not yet placed (it goes) or a
// displaced one not yet looked at (it goes or is kept, by the same look).
func (wr *updateWriter) settle(p string, o, e fileState, content []byte) error {
	root, fp := wr.root, filepath.FromSlash(p)
	gone := e == (fileState{})
	if !gone {
		if err := root.MkdirAll(filepath.Dir(fp), 0o755); err != nil {
			return inCopy(err)
		}
	}
	dir, err := openDir(root, p)
	if errors.Is(err, fs.ErrNotExist) && gone {
		return nil
	}
	if err != nil {
		return inCopy(err)
	}
	defer dir.Close()
	base := path.Base(p)
	tmp := stageName(p, wr.id)

	w, err := workState(root, p, wr.sha256)
	if err != nil {
		return inCopy(err)
	}
	// An empty folder where the merge has a file or a link is nothing, as
	// git has it: it goes, and the path is free. One that holds anything
	// stays, and the path is left and named.
	if !gone && w.mode == "other" {
		if fi, err := root.Lstat(fp); err == nil && fi.IsDir() && root.Remove(fp) == nil {
			if w, err = workState(root, p, wr.sha256); err != nil {
				return err
			}
		}
	}
	// What to do, and the file to put in place.
	const (
		nothing = iota
		install
		moveAside
	)
	act, stage, link, expect, perm := nothing, content, "", w, e.perm
	staged := e.treeEntry
	switch {
	case w == e:
		// Holds what the merge has already (for a removal: gone already).
	case w == o && gone:
		act = moveAside
	case w == o && e.mode == "120000":
		target, err := wr.s.shadowGit(wr.ctx, "cat-file", "blob", e.sha)
		if err != nil {
			return err
		}
		act, link = install, string(target)
	case w == o:
		act = install
	default:
		// Changed since the copy was saved: never replaced by the merge's.
		wr.left[p] = true
		joined, mine, ok, err := wr.s.joined(wr.ctx, root, p, w.treeEntry, o.treeEntry, e.treeEntry)
		if err != nil {
			return inCopy(err)
		}
		if ok {
			act, stage, perm = install, joined, w.perm
			expect = fileState{treeEntry{w.mode, blobID(mine, wr.sha256)}, w.perm}
			staged = treeEntry{w.mode, blobID(joined, wr.sha256)}
		}
	}
	// A file of this update's own name left staged by a stopped write.
	lt, err := workState(wr.stage, tmp, wr.sha256)
	if err != nil {
		return err
	}
	if lt != (fileState{}) {
		ours := lt == o || (!gone && sameContent(lt.treeEntry, e.treeEntry)) || (act == install && sameContent(lt.treeEntry, staged))
		if err := wr.dispose(dir, p, tmp, lt, ours, staged); err != nil {
			return err
		}
	}
	switch act {
	case install:
		if link != "" {
			err = wr.stage.Symlink(link, tmp)
		} else {
			err = writeNew(wr.stage, tmp, stage, perm)
		}
		if err != nil {
			return err
		}
		if testBeforeSwap != nil {
			if err := testBeforeSwap(p); err != nil {
				return err
			}
		}
		there, swapped := w != (fileState{}), false
		for try := 0; ; try++ {
			if there {
				err = swapRename(wr.stageDir, tmp, dir, base)
				swapped = err == nil
			} else {
				err = renamePlace(wr.stageDir, tmp, dir, base)
			}
			if err == nil {
				break
			}
			if noSwap(err) {
				wr.stage.Remove(tmp)
				return ErrNoSwap
			}
			// The name was taken, or freed, since it was looked at: the
			// other rename, a few times at most.
			if try < 8 && (errors.Is(err, fs.ErrExist) || errors.Is(err, fs.ErrNotExist)) {
				there = !there
				continue
			}
			wr.stage.Remove(tmp)
			// The staging folder is AgentBus's own and open already: a
			// rename it refuses is the copy's folder refusing.
			return inCopy(err)
		}
		if !swapped {
			return nil
		}
		// The file the swap displaced: as it was read, it goes; anything
		// else is kept.
		d, err := workState(wr.stage, tmp, wr.sha256)
		if err != nil {
			return err
		}
		return wr.dispose(dir, p, tmp, d, d == expect, staged)
	case moveAside:
		if testBeforeSwap != nil {
			if err := testBeforeSwap(p); err != nil {
				return err
			}
		}
		err := renamePlace(dir, base, wr.stageDir, tmp)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if noSwap(err) {
			return ErrNoSwap
		}
		if err != nil {
			return inCopy(err)
		}
		d, err := workState(wr.stage, tmp, wr.sha256)
		if err != nil {
			return err
		}
		if err := wr.dispose(dir, p, tmp, d, d == o, treeEntry{}); err != nil {
			return err
		}
		if testAfterMove != nil {
			return testAfterMove(p)
		}
		return nil
	}
	return nil
}

// settleOrLeave is settle, for a path the copy may refuse to change.
func (wr *updateWriter) settleOrLeave(p string, o, e fileState, content []byte) error {
	err := wr.settle(p, o, e, content)
	var refused *copyRefused
	if errors.As(err, &refused) {
		// The copy refuses this path (a folder the agent made read-only,
		// say): it is left as it is and named, and its modes are never
		// widened. Every later finish leaves it the same way, so the
		// update ends and the turn's end checkpoint can be taken.
		wr.left[p] = true
		return nil
	}
	return err
}

// copyRefused is a permission the copy's own files or folders refused, as
// against one of AgentBus's own (its staging folder, its private git),
// which stops the write.
type copyRefused struct{ err error }

func (e *copyRefused) Error() string { return e.err.Error() }
func (e *copyRefused) Unwrap() error { return e.err }

// inCopy marks err, from a step on the copy's own files or folders, as the
// copy's refusal when it is a permission error.
func inCopy(err error) error {
	if errors.Is(err, fs.ErrPermission) {
		return &copyRefused{err}
	}
	return err
}

// StopWritesForTest, for tests of other packages, stops every update's
// write right before it settles a path, with the error f answers for it
// (nil goes on). It answers a func that removes the stop.
func StopWritesForTest(f func(path string) error) (undo func()) {
	testStopWrite = f
	return func() { testStopWrite = nil }
}

// testAfterMove, in tests, is called once a path the merge removes is moved
// out of the copy, before the folders above it are cleared; an error stops
// the write there.
var testAfterMove func(path string) error

// pruneAbove removes the folders above path p that are empty, nearest
// first, up to the first that is not: git keeps no empty folder, so the
// merge's tree has none where its last file went.
func pruneAbove(root *os.Root, p string) {
	for d := path.Dir(p); d != "."; d = path.Dir(d) {
		if err := root.Remove(filepath.FromSlash(d)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return
		}
	}
}

// sameContent says a and b hold the same content, whatever their mode's
// executable bit.
func sameContent(a, b treeEntry) bool {
	return a.sha == b.sha && (a.mode == "120000") == (b.mode == "120000") && a.mode != "other" && a.sha != ""
}

// dispose ends the file named tmp in the staging folder, which holds st
// and stands for path p. One that
// is ours to drop (its content is in the copy's private git, or was made
// by this write) goes. Any other was written since the copy was saved: it
// is kept (keep) and then goes, and p is named for a look. A folder, which
// no blob can hold, is put back where it was, and p is left as it is.
// staged is the new file this write made for p, zero for a removal.
func (wr *updateWriter) dispose(dir *os.File, p, tmp string, st fileState, ours bool, staged treeEntry) error {
	if ours {
		return wr.stage.Remove(tmp)
	}
	wr.left[p] = true
	if st.mode != "other" {
		if err := wr.keep(p, tmp, st); err != nil {
			return err
		}
		return wr.stage.Remove(tmp)
	}
	base := path.Base(p)
	if staged == (treeEntry{}) {
		// Moved aside for a removal: back under its name, if still free.
		if err := renamePlace(wr.stageDir, tmp, dir, base); err != nil {
			return errChangedAgain
		}
		return nil
	}
	// Swapped out by this write's new file: swapped back.
	if err := swapRename(wr.stageDir, tmp, dir, base); err != nil {
		return errChangedAgain
	}
	back, err := workState(wr.stage, tmp, wr.sha256)
	if err != nil {
		return err
	}
	switch {
	case back == (fileState{}):
		return nil
	case back.mode == "other":
		return errChangedAgain
	case sameContent(back.treeEntry, staged):
		return wr.stage.Remove(tmp)
	}
	if err := wr.keep(p, tmp, back); err != nil {
		return err
	}
	return wr.stage.Remove(tmp)
}

// noteLeft saves, once, what path p holds right after the write left it,
// into the update's record in the copy's private git: what the update left
// there, which an apply refuses until a turn changes it. A write that stops
// and is finished later keeps the first one, so a change the agent made to
// the path in between counts as its resolution.
func (wr *updateWriter) noteLeft(p string) error {
	kept := false
	for _, k := range wr.u.Kept {
		kept = kept || k.Path == p
	}
	if !wr.left[p] && !kept {
		return nil
	}
	if _, ok := wr.u.LeftAs[p]; ok {
		return nil
	}
	u := *wr.u
	u.LeftAs = maps.Clone(u.LeftAs)
	if u.LeftAs == nil {
		u.LeftAs = map[string]string{}
	}
	u.LeftAs[p] = heldHash(wr.root, p)
	line, err := wr.s.saveUpdate(wr.ctx, u)
	if err != nil {
		return err
	}
	if err := wr.s.shadowGitStdin(wr.ctx, line, "update-ref", "--stdin"); err != nil {
		return err
	}
	wr.u.LeftAs = u.LeftAs
	return nil
}

// keep writes what the staged file tmp holds, which path p held when it was
// replaced, into the copy's private git: the content as a blob under a ref
// of its own, and its name in the update's record, in one ref transaction.
// It is done before that file is removed, so a stop cannot lose it, and it
// never is a file of the copy, so no apply can see it.
func (wr *updateWriter) keep(p, tmp string, st fileState) error {
	var content []byte
	k := Kept{Path: p}
	if st.mode == "120000" {
		t, err := wr.stage.Readlink(tmp)
		if err != nil {
			return err
		}
		content, k.Link = []byte(t), true
	} else {
		b, err := wr.stage.ReadFile(tmp)
		if err != nil {
			return err
		}
		content, k.Mode = b, "0"+strconv.FormatUint(uint64(st.perm), 8)
	}
	id, err := wr.s.writeBlob(wr.ctx, content)
	if err != nil {
		return err
	}
	k.Blob = id
	u := *wr.u
	if !slices.Contains(u.Kept, k) {
		u.Kept = append(slices.Clone(u.Kept), k)
		sort.Slice(u.Kept, func(i, j int) bool {
			if u.Kept[i].Path != u.Kept[j].Path {
				return u.Kept[i].Path < u.Kept[j].Path
			}
			return u.Kept[i].Blob < u.Kept[j].Blob
		})
	}
	line, err := wr.s.saveUpdate(wr.ctx, u)
	if err != nil {
		return err
	}
	if err := wr.s.shadowGitStdin(wr.ctx, "update "+keptRefs+u.ID+"/"+id+" "+id+"\n"+line, "update-ref", "--stdin"); err != nil {
		return err
	}
	wr.u.Kept = u.Kept
	return nil
}

// writeNew makes the new file rel of the copy with content and perm. It
// never opens a file that is there.
func writeNew(root *os.Root, rel string, content []byte, perm fs.FileMode) error {
	f, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(content)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = root.Chmod(rel, perm)
	}
	if err != nil {
		root.Remove(rel)
	}
	return err
}

// joined is p, changed after the update saved the copy (it holds w), joined
// with what the merge has (e) by git's merge-file, with what the save had
// (o) as the base: where both changed the same lines the result has
// conflict markers, under the labels an apply refuses a file for
// (workspace.HasMergeMarkers), and nothing of what p holds is left out.
// mine is p's content as read. ok is false, and p is to be left as it is,
// for a file that is not text on either side, one the merge did not change
// in content, and one that holds such markers already.
func (s *Space) joined(ctx context.Context, root *os.Root, p string, w, o, e treeEntry) (out, mine []byte, ok bool, err error) {
	if !regularMode(w.mode) || !regularMode(e.mode) || o.sha == e.sha {
		return nil, nil, false, nil
	}
	base, merged := o.sha, e.sha
	if !regularMode(o.mode) {
		base = ""
	}
	if mine, err = root.ReadFile(filepath.FromSlash(p)); err != nil {
		return nil, nil, false, nil // a link put there since: left as it is
	}
	if marked, _ := workspace.HasMergeMarkers(bytes.NewReader(mine)); marked {
		return nil, nil, false, nil
	}
	tmp := s.updateTmpDir()
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return nil, nil, false, err
	}
	file := func(name string, b []byte) (string, error) {
		f := filepath.Join(tmp, name)
		return f, os.WriteFile(f, b, 0o600)
	}
	blob := func(sha string) ([]byte, error) {
		if sha == "" {
			return nil, nil
		}
		return s.shadowGit(ctx, "cat-file", "blob", sha)
	}
	bb, err := blob(base)
	if err != nil {
		return nil, nil, false, err
	}
	mb, err := blob(merged)
	if err != nil {
		return nil, nil, false, err
	}
	of, err := file("left-yours", mine)
	if err != nil {
		return nil, nil, false, err
	}
	defer os.Remove(of)
	bf, err := file("left-base", bb)
	if err != nil {
		return nil, nil, false, err
	}
	defer os.Remove(bf)
	mf, err := file("left-update", mb)
	if err != nil {
		return nil, nil, false, err
	}
	defer os.Remove(mf)
	out, _, code, _ := s.runGit(ctx, "merge-file", "-p", "-L", workspace.MergeOurs, "-L", "base", "-L", workspace.MergeTheirs, of, bf, mf)
	if code < 0 || code >= 128 {
		return nil, nil, false, ctx.Err() // not text: left as it is
	}
	if bytes.Equal(out, mine) {
		return nil, nil, false, nil
	}
	return out, mine, true, nil
}

// sortedUnion is a and b, each once, sorted; nil when both are empty.
func sortedUnion(a, b []string) []string {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, p := range append(append([]string{}, a...), b...) {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}
