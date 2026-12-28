package isolation

// Checkpoints as every backend keeps them, in the space's record:
//
//	checkpoints/<seq>-<name>.json  the checkpoint: its tree, and the files it saved
//	trees/<sha256>                 a folder's tree (tree.go)
//	objects/<sha256>               a saved file, by the hash of its content
//
// A checkpoint is a Merkle tree of the space's files: each file by its size,
// modification time, mode and hash, each folder by the hash of its tree. It
// writes only the trees that changed, and Diff and Apply walk only the
// folders whose trees differ. A checkpoint saves each file that changed
// since the one before it, so a later Apply can write the file as it was at
// that checkpoint even after later turns changed it again. The Base
// checkpoint saves nothing (but git's, git.go): it is the person's folder as
// it was, and Apply only compares against it. Saving is a copy-on-write clone where the disk
// has one. A checkpoint from before the trees, with every file in its own
// <seq>-<name>.snap.json, is turned into a tree when first read (migrate).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/staysup/agentbus/workspace"
)

// checkpointName is a checkpoint's name: a turn id, with .start for a turn's
// start, or Base.
var checkpointName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

// header is a checkpoint's own file.
type header struct {
	Checkpoint Checkpoint `json:"checkpoint"`
	// Saved are the hashes of the files this checkpoint saved.
	Saved []string `json:"saved,omitempty"`
	// Tree is the checkpoint's files; nil in a checkpoint from before the
	// trees, until migrate makes it.
	Tree *treeState `json:"tree,omitempty"`
	file string
}

// treeState is a checkpoint's files: the tree of its top folder, and what a
// Snapshot of it says besides its files. A checkpoint from an earlier build
// may also hold git's state (git, head, git_tree): it is no longer read.
type treeState struct {
	Root string `json:"root"`
	// ID is the checkpoint's snapshot id: its content tree's
	// (workspace.ContentTrees). Empty when a file of it is not hashed.
	ID        string `json:"id,omitempty"`
	Taken     int64  `json:"taken,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// stateOf is snap's state but its files, with root.
func stateOf(snap *workspace.Snapshot, root string) treeState {
	return treeState{Root: root, Taken: snap.Taken(), Truncated: snap.Truncated()}
}

// snapshot is an empty Snapshot with st's state, to fill with Set.
func (st treeState) snapshot() *workspace.Snapshot {
	snap := workspace.Empty()
	snap.SetTaken(time.Unix(0, st.Taken))
	if st.Truncated {
		snap.SetTruncated()
	}
	return snap
}

// locks keeps one change of a space at a time, in this process.
var locks sync.Map // state folder -> *sync.Mutex

// applyMu keeps one apply at a time in this process, whatever folder it
// writes to: two sessions copied from one folder, or from a folder and one
// inside it, must not both pass the conflict check and then write over each
// other. An apply is short, so one lock for all of them costs little.
var applyMu sync.Mutex

func lock(s *Space) func() {
	m, _ := locks.LoadOrStore(s.state(), &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

func (s *Space) checkpointDir() string { return filepath.Join(s.state(), "checkpoints") }
func (s *Space) objectDir() string     { return filepath.Join(s.state(), "objects") }

// headers lists s's checkpoints, oldest first.
func headers(s *Space) ([]header, error) {
	entries, err := os.ReadDir(s.checkpointDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []header
	for _, e := range entries {
		n := e.Name()
		if !strings.HasSuffix(n, ".json") || strings.HasSuffix(n, ".snap.json") || strings.HasPrefix(n, ".") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(s.checkpointDir(), n))
		if err != nil {
			return nil, err
		}
		var h header
		if err := json.Unmarshal(b, &h); err != nil {
			return nil, errors.New("isolation: a checkpoint could not be read")
		}
		h.file = strings.TrimSuffix(n, ".json")
		if h.Tree != nil {
			h.Checkpoint.Root = h.Tree.ID
		}
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Checkpoint.Seq < out[j].Checkpoint.Seq })
	return out, nil
}

func find(list []header, name string) (header, bool) {
	for _, h := range list {
		if h.Checkpoint.Name == name {
			return h, true
		}
	}
	return header{}, false
}

// migrate turns each checkpoint of list from before the trees into a tree,
// in list too: its .snap.json becomes trees, and its header names the top
// one. The lock is held.
func migrate(s *Space, t *trees, list []header) error {
	for i := range list {
		h := &list[i]
		if h.Tree != nil {
			continue
		}
		snapFile := filepath.Join(s.checkpointDir(), h.file+".snap.json")
		b, err := os.ReadFile(snapFile)
		if err != nil {
			return errTree
		}
		var snap workspace.Snapshot
		if err := json.Unmarshal(b, &snap); err != nil {
			return errTree
		}
		st, n, err := t.fromSnapshot(nil, nil, &snap)
		if err != nil {
			return err
		}
		if err := t.flush(); err != nil {
			return err
		}
		h.Tree, h.Checkpoint.Files, h.Checkpoint.Root = &st, n, st.Root
		hb, _ := json.Marshal(h)
		if err := writeFileAtomic(filepath.Join(s.checkpointDir(), h.file+".json"), hb); err != nil {
			return err
		}
		os.Remove(snapFile)
	}
	return nil
}

// fromSnapshot records cur as a tree: the tree of prev with each file gone
// removed, then each file that differs from old (prev's files) set. With no
// prev, every file of cur.
func (t *trees) fromSnapshot(prev *treeState, old, cur *workspace.Snapshot) (treeState, int, error) {
	root, count := emptyTree, 0
	if prev != nil {
		root, count = prev.Root, -1
	}
	ed := t.edit(root, count)
	// Removals first: a file made where a folder was, or a folder where a
	// file was, must not be taken out again with the old one.
	if old != nil {
		for _, rel := range old.Paths() {
			if _, ok := cur.File(rel); !ok {
				if err := ed.remove(rel); err != nil {
					return treeState{}, 0, err
				}
			}
		}
	}
	for _, rel := range cur.Paths() {
		f, _ := cur.File(rel)
		if old != nil {
			if o, ok := old.File(rel); ok && o == f {
				continue
			}
		}
		if err := ed.set(rel, f); err != nil {
			return treeState{}, 0, err
		}
	}
	h, n := ed.finish()
	if n < 0 {
		n = old.Len() // nothing edited: prev's files
	}
	return stateOf(cur, h), n, nil
}

// learnedFix gives a file not hashed the hash learned for its Base content
// since, when it still has the size, time and mode the Base saw.
func learnedFix(learned map[string]workspace.File) func(string, workspace.File) workspace.File {
	return func(rel string, f workspace.File) workspace.File {
		if l, ok := learned[rel]; ok && f.Hash == "" && f.Size == l.Size && f.ModTime == l.ModTime && f.Mode == l.Mode {
			return l
		}
		return f
	}
}

// checkpoints is Backend.Checkpoints.
func checkpoints(s *Space) ([]Checkpoint, error) {
	list, err := headers(s)
	if err != nil {
		return nil, err
	}
	out := make([]Checkpoint, len(list))
	for i, h := range list {
		out[i] = h.Checkpoint
	}
	return out, nil
}

// keeper is how a backend reads its space's files for a checkpoint.
type keeper interface {
	// take records the space's files now as a tree in t, and answers it and
	// the count of its files: prev is the latest checkpoint, or nil for the
	// Base. A file prev's hash is kept for (workspace.Keeps) keeps it; any
	// other is passed to save, which saves it and answers its hash. The Base
	// may leave hashes empty (not hashed), and saves only what it passes to
	// save.
	take(s *Space, t *trees, prev *treeState, save workspace.Hasher) (treeState, int, error)
	// learn hashes rel as the Base holds it, f, when that content can still
	// be read as it was; save it too when it is small. ok is false when it
	// cannot be read as it was.
	learn(s *Space, rel string, f workspace.File) (hash string, saved, ok bool)
}

// baseHasher hashes, for a Base walk, symbolic links and every file changed
// since a little before start (workspace.Racy: a file written in the same
// clock tick as the copy was made can change again without its time
// changing); any other file is recorded by size, modification time and mode
// only. Each link is saved too, under objects, as a link costs nothing to
// keep: an apply that puts a link back as the Base had it reads it there.
func baseHasher(ctx context.Context, start time.Time, objects string) workspace.Hasher {
	since := start.Add(-workspace.Racy).UnixNano()
	return func(rt *os.Root, rel string, info fs.FileInfo) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			if err := os.MkdirAll(objects, 0o700); err != nil {
				return "", err
			}
			return saveObjectIn(ctx, rt, rel, info, objects)
		}
		if info.ModTime().UnixNano() < since {
			return "", nil
		}
		return workspace.HashIn(ctx, rt, rel, info)
	}
}

// beforeRead is called with each file's path, from the top of what is read,
// after the folder was listed and before the file is read: a test makes a
// turn's change there, at the one moment it is looked for.
var beforeRead = func(rel string) {}

// checkpoint is Backend.Checkpoint, with k reading the files.
//
// What is hashed: the Base hashes nothing but symbolic links and recently
// written files (baseHasher). A later checkpoint hashes a file only when its
// size, modification time or mode changed, and hashes it once: it clones the
// file into the saved files and hashes the clone. When such a file has no
// hash yet (the Base did not hash it), learnBase hashes its Base content
// where that is still to be read, so a file only touched is not a change.
func checkpoint(s *Space, name string, k keeper) (Checkpoint, error) {
	if !checkpointName.MatchString(name) {
		return Checkpoint{}, ErrBadName
	}
	unlock := lock(s)
	defer unlock()
	list, err := headers(s)
	if err != nil {
		return Checkpoint{}, err
	}
	if h, ok := find(list, name); ok {
		return h.Checkpoint, nil
	}
	t := s.trees()
	if err := migrate(s, t, list); err != nil {
		return Checkpoint{}, err
	}
	var prev *treeState
	if len(list) > 0 {
		prev = list[len(list)-1].Tree
	}
	if err := os.MkdirAll(s.objectDir(), 0o700); err != nil {
		return Checkpoint{}, err
	}
	var saved []string
	unread := false
	save := func(rt *os.Root, rel string, info fs.FileInfo) (string, error) {
		if err := s.stopCtx().Err(); err != nil {
			return "", err
		}
		beforeRead(rel)
		h, err := saveObjectIn(s.stopCtx(), rt, rel, info, s.objectDir())
		if workspace.Stopped(err) {
			return "", err
		}
		if err != nil {
			unread = true
			return "", errNotRead
		}
		saved = append(saved, h)
		return h, nil
	}
	cur, files, err := k.take(s, t, prev, save)
	if err == nil && unread && prev != nil {
		err = errNotRead
	}
	if err != nil {
		return Checkpoint{}, err
	}
	if prev != nil {
		changed, err := t.diff(prev.Root, cur.Root, nil)
		if err != nil {
			return Checkpoint{}, err
		}
		if err := removedOnly(s.Dir, cur, changed); err != nil {
			return Checkpoint{}, err
		}
		// A truncated prev may lack a file it could not read, which no
		// check above then sees: hold cur to the latest whole checkpoint
		// too, as an apply may start there.
		if whole := lastWhole(list); prev.Truncated && whole != nil {
			since, err := t.diff(whole.Root, cur.Root, nil)
			if err != nil {
				return Checkpoint{}, err
			}
			if err := removedOnly(s.Dir, cur, since); err != nil {
				return Checkpoint{}, err
			}
		}
		learned, err := learnBase(s, k, changed)
		if err != nil {
			return Checkpoint{}, err
		}
		fix := learnedFix(readLearned(s))
		left := 0
		for _, d := range changed {
			if !d.inA || !d.inB {
				left++
				continue
			}
			if a, b := fix(d.rel, d.a), fix(d.rel, d.b); a.Hash != b.Hash || a.Mode != b.Mode {
				left++
			}
		}
		if left == 0 {
			// What was learned stays: its saved Base content is the old
			// side of the file's diff once it changes.
			dropUnlisted(s, list, saved, learned)
			return list[len(list)-1].Checkpoint, nil
		}
		saved = append(saved, learned...)
	}
	if id, ok, err := t.contentOf(cur.Root, nil); err != nil {
		return Checkpoint{}, err
	} else if ok {
		cur.ID = id
	}
	if err := t.flush(); err != nil {
		return Checkpoint{}, err
	}
	seq := 1
	if len(list) > 0 {
		seq = list[len(list)-1].Checkpoint.Seq + 1
	}
	h := header{Checkpoint: Checkpoint{Name: name, Seq: seq, Time: time.Now().UTC(), Files: files, Root: cur.ID}, Saved: dedupe(saved), Tree: &cur}
	if err := os.MkdirAll(s.checkpointDir(), 0o700); err != nil {
		return Checkpoint{}, err
	}
	// The header is the checkpoint: it exists once it is written.
	hb, _ := json.Marshal(h)
	if err := writeFileAtomic(filepath.Join(s.checkpointDir(), fmt.Sprintf("%08d-%s", seq, name)+".json"), hb); err != nil {
		return Checkpoint{}, err
	}
	return h.Checkpoint, nil
}

// One rule holds every backend's later checkpoint to what it could read,
// so a backend cannot get it wrong on its own. A file is recorded as
// removed only when it is gone from the copy; one that could not be read is
// never taken as removed, as an apply would carry that out in the person's
// folder. Two checks hold it, here rather than in each take:
//
//   - every file a take passes to save is read here. One that cannot be
//     read (save's error is errNotRead) fails the checkpoint, whatever the
//     backend made of the error;
//   - a take may not visit a file at all, such as one in a folder it could
//     not list. What the Base could not list is opaque (Space.Opaque):
//     left out of the Base and every later checkpoint, whatever is put
//     there, so no apply touches it. Any other folder a later walk cannot
//     list was seen before, and fails the checkpoint (Space.walk): a file
//     in it that no checkpoint saw since is a removal from the Base's side,
//     which removedOnly cannot catch, as it compares with the previous
//     checkpoint only. removedOnly checks each file the checkpoint would
//     record as removed against the copy itself.
//
// A Base (no prev) removes nothing, so neither applies there. After a
// truncated checkpoint, removals are checked against the latest whole one
// as well, since the truncated one may lack a file it could not read.

// removedOnly fails with errNotRead when a file changed records as removed
// may still be in the copy at dir (stillThere). A truncated tree is never
// applied, so it is not checked.
func removedOnly(dir string, cur treeState, changed []fileDiff) error {
	if cur.Truncated {
		return nil
	}
	for _, d := range changed {
		if d.inA && !d.inB && stillThere(dir, d.rel) {
			return errNotRead
		}
	}
	return nil
}

// lastWhole is the tree of the latest checkpoint in list whose walk was
// not truncated, or nil.
func lastWhole(list []header) *treeState {
	for i := len(list) - 1; i >= 0; i-- {
		if tr := list[i].Tree; tr != nil && !tr.Truncated {
			return tr
		}
	}
	return nil
}

// learnBase hashes the Base content of each file in changed that the
// earlier side holds unhashed, where it is needed: a file of the same size
// (it may be only touched), or a small one (its diff shows the Base
// content). Each hash learned is kept in the space's learned record, which
// learnedFix lays over every checkpoint holding the file unhashed. A big
// file whose size changed stays unhashed: it changed, and reading it would
// cost a read of the whole file. It answers the saved files it made.
func learnBase(s *Space, k keeper, changed []fileDiff) ([]string, error) {
	var saved []string
	var learned map[string]workspace.File
	for _, d := range changed {
		p := d.a
		if !d.inA || p.Hash != "" || !p.Mode.IsRegular() {
			continue
		}
		if p.Size > MaxFileDiff && !(d.inB && d.b.Size == p.Size) {
			continue
		}
		if learned == nil {
			learned = readLearned(s)
		}
		if l, ok := learned[d.rel]; ok && l.Size == p.Size && l.ModTime == p.ModTime && l.Mode == p.Mode {
			continue // learned before
		}
		h, kept, ok := k.learn(s, d.rel, p)
		if !ok {
			continue
		}
		p.Hash = h
		learned[d.rel] = p
		if kept {
			saved = append(saved, h)
		}
	}
	if learned == nil {
		return nil, nil
	}
	b, _ := json.Marshal(learned)
	return saved, writeFileAtomic(filepath.Join(s.state(), "learned.json"), b)
}

// readLearned is the space's learned Base hashes, by path.
func readLearned(s *Space) map[string]workspace.File {
	out := map[string]workspace.File{}
	if b, err := os.ReadFile(filepath.Join(s.state(), "learned.json")); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

// learnFrom is learn for a Base whose content is the file rel of the folder
// base while its size, modification time and mode are f's: hashed from a
// clone of it, so what is hashed is what is saved, and checked again after.
// base is read through an os.Root, as every folder a checkpoint reads.
func learnFrom(base, rel string, f workspace.File, objects string) (string, bool, bool) {
	rt, err := os.OpenRoot(base)
	if err != nil {
		return "", false, false
	}
	defer rt.Close()
	var fi fs.FileInfo
	same := func() bool {
		var err error
		fi, err = rt.Lstat(rel)
		return err == nil && fi.Mode() == f.Mode && fi.Size() == f.Size && fi.ModTime().UnixNano() == f.ModTime
	}
	if !same() {
		return "", false, false
	}
	var h string
	kept := f.Size <= MaxFileDiff
	if kept {
		if err = os.MkdirAll(objects, 0o700); err == nil {
			h, err = saveObjectIn(context.Background(), rt, rel, fi, objects)
		}
	} else {
		h, err = workspace.HashIn(context.Background(), rt, rel, fi)
	}
	if err != nil || !same() {
		return "", false, false
	}
	return h, kept, true
}

// dropUnlisted removes the saved files a checkpoint that recorded nothing
// saved, unless a checkpoint lists them or they are kept.
func dropUnlisted(s *Space, list []header, saved, kept []string) {
	listed := map[string]bool{}
	for _, o := range kept {
		listed[o] = true
	}
	// A Base content learned before is the old side of a diff to come.
	for _, f := range readLearned(s) {
		listed[f.Hash] = true
	}
	for _, h := range list {
		for _, o := range h.Saved {
			listed[o] = true
		}
	}
	for _, o := range saved {
		if !listed[o] {
			os.Remove(filepath.Join(s.objectDir(), o))
		}
	}
}

func dedupe(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, h := range in {
		if !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	return out
}

// saveObjectIn saves the file rel of rt, whose Lstat is info, under objects
// by its hash, and answers the hash: a clone where the disk has them, hashed
// once. A symbolic link is saved as a link to the same target, never
// followed. rel is read through rt only, and only while it is still the file
// info describes (workspace.OpenIn), so nothing outside rt's folder is ever
// saved, whatever a turn swaps in while it is read.
func saveObjectIn(ctx context.Context, rt *os.Root, rel string, info fs.FileInfo, objects string) (string, error) {
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := rt.Readlink(rel)
		if err != nil {
			return "", err
		}
		h := linkHash(target)
		dst := filepath.Join(objects, h)
		if _, err := os.Lstat(dst); err == nil {
			return h, nil
		}
		tmp := filepath.Join(objects, ".tmp-"+strconv.FormatInt(time.Now().UnixNano(), 36))
		if err := os.Symlink(target, tmp); err != nil {
			return "", err
		}
		if err := os.Rename(tmp, dst); err != nil {
			os.Remove(tmp)
			return "", err
		}
		return h, nil
	case info.Mode().IsRegular():
		in, err := workspace.OpenIn(rt, rel, info)
		if err != nil {
			return "", err
		}
		defer in.Close()
		tmp, err := os.CreateTemp(objects, ".tmp-")
		if err != nil {
			return "", err
		}
		tmp.Close()
		os.Remove(tmp.Name()) // a clone needs a name that is free
		if err := cloneFrom(ctx, in, tmp.Name(), info.Mode().Perm()); err != nil {
			os.Remove(tmp.Name())
			return "", err
		}
		h, _, err := workspace.HashOf(tmp.Name())
		if err != nil {
			os.Remove(tmp.Name())
			return "", err
		}
		dst := filepath.Join(objects, h)
		if _, err := os.Lstat(dst); err == nil {
			os.Remove(tmp.Name())
		} else if err := os.Rename(tmp.Name(), dst); err != nil {
			os.Remove(tmp.Name())
			return "", err
		}
		return h, nil
	}
	return "", errors.New("isolation: not a file")
}

// linkHash is a symbolic link's hash, as workspace.Walk makes it.
func linkHash(target string) string {
	sum := sha256.Sum256([]byte("link:" + target))
	return hex.EncodeToString(sum[:])
}

// pair reads the checkpoints from and to, from no later than to, as two
// Snapshots that hold only the files that differ between them, each with
// the hash learned for it since: all Diff and Apply look at. list is
// migrated first.
func pair(s *Space, list []header, from, to string) (a, b *workspace.Snapshot, ha, hb header, err error) {
	var ok bool
	if ha, ok = find(list, from); !ok {
		return nil, nil, ha, hb, ErrNoCheckpoint
	}
	if hb, ok = find(list, to); !ok {
		return nil, nil, ha, hb, ErrNoCheckpoint
	}
	if ha.Checkpoint.Seq > hb.Checkpoint.Seq {
		return nil, nil, ha, hb, ErrOrder
	}
	t := s.trees()
	if err := migrate(s, t, list); err != nil {
		return nil, nil, ha, hb, err
	}
	ha, _ = find(list, from)
	hb, _ = find(list, to)
	changed, err := t.diff(ha.Tree.Root, hb.Tree.Root, learnedFix(readLearned(s)))
	if err != nil {
		return nil, nil, ha, hb, err
	}
	a, b = ha.Tree.snapshot(), hb.Tree.snapshot()
	for _, d := range changed {
		if d.inA {
			a.Set(d.rel, d.a)
		}
		if d.inB {
			b.Set(d.rel, d.b)
		}
	}
	return a, b, ha, hb, nil
}

// diff is Backend.Diff. A file's content comes from its saved copy, so the
// diff of an older checkpoint shows that checkpoint, not the folder now. Each
// changed text file also gets its own unified diff (addFileDiffs).
func diff(s *Space, from, to string) (workspace.Changes, error) {
	unlock := lock(s)
	defer unlock()
	list, err := headers(s)
	if err != nil {
		return workspace.Changes{}, err
	}
	a, b, ha, hb, err := pair(s, list, from, to)
	if err != nil {
		return workspace.Changes{}, err
	}
	objects, err := os.OpenRoot(s.objectDir())
	if err != nil {
		objects = nil
	} else {
		defer objects.Close()
	}
	dir, err := os.OpenRoot(s.Dir)
	if err != nil {
		dir = nil
	} else {
		defer dir.Close()
	}
	end := func(rel string, f workspace.File, max int) ([]byte, bool) { return readEnd(objects, dir, rel, f, max) }
	read := func(rel string, max int) ([]byte, bool) {
		f, ok := b.File(rel)
		if !ok {
			return nil, false
		}
		return end(rel, f, max)
	}
	c := workspace.Diff(a, b, read)
	addFileDiffs(s, end, a, b, &c)
	c.From, c.To = ha.Checkpoint.Name, hb.Checkpoint.Name
	return c, nil
}

// readEnd reads the file rel as a checkpoint holds it, f, at most max
// bytes: its saved copy, or the file in the space's folder while it still
// has f's hash.
func readEnd(objects, dir *os.Root, rel string, f workspace.File, max int) ([]byte, bool) {
	if f.Mode&fs.ModeSymlink != 0 || f.Hash == "" {
		return nil, false
	}
	if objects != nil {
		if body, ok := readRegular(objects, f.Hash, max); ok {
			return body, true
		}
	}
	if dir != nil {
		return readMatching(dir, rel, f.Hash, max)
	}
	return nil, false
}

// readRegular reads a regular file of rt, at most max bytes.
func readRegular(rt *os.Root, name string, max int) ([]byte, bool) {
	if fi, err := rt.Lstat(name); err != nil || !fi.Mode().IsRegular() || fi.Size() > int64(max) {
		return nil, false
	}
	f, err := rt.Open(name)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(max)+1))
	if err != nil || len(b) > max {
		return nil, false
	}
	return b, true
}

// removeState removes s's record, its own cache folder and its temp folders.
func removeState(s *Space) error {
	if err := removeAll(s.state()); err != nil {
		return err
	}
	if err := removeAll(CacheDir(s)); err != nil {
		return err
	}
	return removeAll(TempDir(s))
}

// removeAll is os.RemoveAll that also removes what a read-only folder holds,
// as a copied module cache has, and a file or folder locked on macOS (Finder's
// Locked, which a clone keeps): p is always the runner's own, a copy or a
// space's record, never the person's folder. A turn may still write in p
// (a process it left), so what p holds is opened up through an os.Root on p,
// never by path: a folder swapped for a link leads nowhere outside p.
// os.RemoveAll itself removes by descriptor and never follows a link.
func removeAll(p string) error {
	if err := os.RemoveAll(p); err == nil {
		return nil
	}
	// p itself: its folder is the runner's, which no turn can swap.
	unlock(p)
	if fi, err := os.Lstat(p); err == nil && fi.IsDir() {
		_ = os.Chmod(p, 0o700)
	}
	if rt, err := os.OpenRoot(p); err == nil {
		openUp(rt, "")
		rt.Close()
	}
	return os.RemoveAll(p)
}

// beforeChange is called with each path, from the top of a copy, that the
// runner is about to change the mode or flags of: a test swaps a folder for
// a link there.
var beforeChange = func(rel string) {}

// openUp unlocks what dir holds and makes each folder in it writable and
// searchable by its owner, deepest last, looked up in dir only. A link is
// unlocked itself (a clone keeps Finder's Locked on a link too), never
// chmodded.
func openUp(dir *os.Root, rel string) {
	names, _ := folderNames(dir)
	for _, n := range names {
		r := path.Join(rel, n)
		beforeChange(r)
		unlockAt(dir, n)
		fi, err := dir.Lstat(n)
		if err != nil || !fi.IsDir() {
			continue
		}
		// Root.Chmod follows a link only inside dir: a folder swapped for
		// one since the Lstat changes one of dir's own, at most.
		_ = dir.Chmod(n, 0o700)
		sub, err := openSub(dir, n, fi)
		if err != nil {
			continue
		}
		openUp(sub, r)
		sub.Close()
	}
}
