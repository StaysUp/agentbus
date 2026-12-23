package run

// A turn's or command's process tree, saved (0.7.1). The tree (procTree) is
// the one source that sees Apple's own programs on macOS, whose environment,
// and so whose tag (proctag), the kernel does not give back. It lived only in
// the runner's memory, so a runner that stopped hard mid-turn left an Apple
// shell of that turn running with nothing to find it. Each tree is now saved
// as one file in the runner's state (Config.TreeDir), with the pid and start
// time of its root and members, when it starts and when a poll adds a member.
// A restarted runner loads them (SavedTrees), and its sweep stops what is
// left of one only once the record says its turn ended, as it does for the
// tag. paperclip saves pid and start time per run the same way.

import (
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// treeFile is where one tree is saved. Only procTree writes it.
type treeFile struct {
	path, turn, workspace string
	gen                   int // under the tree's mu: the snapshot's number

	mu    sync.Mutex
	wrote int  // the newest snapshot written
	gone  bool // removed: nothing is written again
}

// savedFile is a tree file's content: pids and start times only, never a
// command line or an environment. Start is in the process table's own unit;
// Boot names the system's boot, since a start time on Linux counts from it.
type savedFile struct {
	V         int         `json:"v"`
	Turn      string      `json:"turn"`
	Workspace string      `json:"workspace,omitempty"`
	Boot      string      `json:"boot"`
	Root      savedProc   `json:"root"`
	Members   []savedProc `json:"members"`
}

type savedProc struct {
	PID   int   `json:"pid"`
	Start int64 `json:"start"`
}

// newTreeFile is where the tree of turn's child root is saved in dir, or nil
// when dir is empty or turn is not an id's shape.
func newTreeFile(dir, turn, workspace string, root int, rootStart int64) *treeFile {
	if dir == "" || turn == "" || strings.Trim(turn, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") != "" {
		return nil
	}
	return &treeFile{path: filepath.Join(dir, turn+"."+strconv.Itoa(root)+"."+strconv.FormatInt(rootStart, 10)+".json"), turn: turn, workspace: workspace}
}

// save writes the tree as it stands: whole, by a temp file and a rename, so
// a reader finds the old file or the new one. A snapshot older than one
// already written is dropped.
func (t *procTree) save() {
	f := t.file
	boot := bootID()
	if f == nil || boot == "" {
		return // with no boot to name, a file could match another boot's pids
	}
	t.mu.Lock()
	f.gen++
	gen := f.gen
	s := savedFile{V: 1, Turn: f.turn, Workspace: f.workspace, Boot: boot, Root: savedProc{t.root, t.rootStart}, Members: []savedProc{}}
	for pid, start := range t.members {
		if pid != t.root {
			s.Members = append(s.Members, savedProc{pid, start})
		}
	}
	t.mu.Unlock()
	b, err := json.Marshal(s)
	if err != nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gone || gen <= f.wrote {
		return
	}
	f.wrote = gen
	tmp, err := os.CreateTemp(filepath.Dir(f.path), ".tree-*")
	if err != nil {
		return
	}
	_, werr := tmp.Write(b)
	if cerr := tmp.Close(); werr != nil || cerr != nil || os.Rename(tmp.Name(), f.path) != nil {
		_ = os.Remove(tmp.Name())
	}
}

// forget removes the tree's file once nothing of the tree runs. With some
// still running it stays, for the next sweep.
func (t *procTree) forget() {
	if t.file == nil || !t.refresh() {
		return
	}
	t.mu.Lock()
	n := len(t.members)
	t.mu.Unlock()
	if n > 0 {
		return
	}
	t.file.mu.Lock()
	defer t.file.mu.Unlock()
	t.file.gone = true
	_ = os.Remove(t.file.path)
}

// SavedTree is a tree a runner saved, loaded again by SavedTrees, with at
// least one member still running.
type SavedTree struct {
	Turn, Workspace string
	tree            *procTree
	widened         bool // the load found members the file did not name
}

// End stops what is left of the tree, as its turn's own end does, and removes
// its file once nothing of it runs. Call it only once the record says its
// turn ended.
func (s *SavedTree) End(grace time.Duration) {
	s.tree.end(grace)
	s.tree.forget()
}

// Keep saves the tree again when the load widened it, so a member that
// lost its parent since is still named after a later restart.
func (s *SavedTree) Keep() {
	if s.widened {
		s.tree.save()
	}
}

// TreeDir is where the engine saves its turns' trees (Config.TreeDir), for a
// command the runner runs (Command.Trees).
func (e *Engine) TreeDir() string { return e.cfg.TreeDir }

// SavedTrees loads every tree saved in TreeDir but those of a turn skip
// names, and reads the process table once to match them. A member counts
// only while a process with its pid has its start time, so a reused pid is
// never taken for it. A file with no member running, one from another boot
// and one that cannot be read are removed.
func (e *Engine) SavedTrees(skip func(turn string) bool) []*SavedTree {
	trees, _ := loadTrees(e.cfg.TreeDir, skip, e.cfg.Logf) // the sweep: what was read counts
	return trees
}

// savedTreesChecked is SavedTrees with no turn skipped, or loadTrees' error
// when they cannot be read whole. A clear of turns' temp folders clears
// nothing then (ClearIdleTemps); the process sweep keeps what it read.
func (e *Engine) savedTreesChecked() ([]*SavedTree, error) {
	return loadTrees(e.cfg.TreeDir, nil, e.cfg.Logf)
}

// errTreesUnread is saved process trees that could not be read whole: their
// folder, the system's boot, or the process table. Fixed wording.
var errTreesUnread = errors.New("the saved process trees could not be read")

// loadTrees loads the trees saved in dir that still run. Its error says
// they could not be read whole (review P3, 2026-12-21: a process table
// that failed read as no tree running), and the trees it answers then are
// none.
func loadTrees(dir string, skip func(turn string) bool, logf func(string, ...any)) ([]*SavedTree, error) {
	if dir == "" {
		return nil, nil
	}
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, errTreesUnread
	}
	boot := bootID()
	if boot == "" {
		return nil, errTreesUnread // no boot to match a file by: nothing is trusted, nothing removed
	}
	var all []*SavedTree
	minStart := int64(math.MaxInt64)
	for _, ent := range ents {
		name := ent.Name()
		if !strings.HasSuffix(name, ".json") || strings.HasPrefix(name, ".") {
			continue
		}
		path := filepath.Join(dir, name)
		var f savedFile
		b, err := os.ReadFile(path)
		if err != nil || json.Unmarshal(b, &f) != nil || f.V != 1 || f.Root.PID <= 1 {
			logf("run.trees unreadable=%s", name)
			_ = os.Remove(path)
			continue
		}
		if f.Boot != boot {
			_ = os.Remove(path)
			continue
		}
		if skip != nil && skip(f.Turn) {
			continue
		}
		// The root is a member here: its child is not this process's, and
		// for a command it is /bin/sh, which carries no tag on macOS.
		t := &procTree{root: f.Root.PID, rootStart: f.Root.Start, rootGone: true, loaded: true,
			members: map[int]int64{f.Root.PID: f.Root.Start}, read: procTable, stop: make(chan struct{}),
			file: &treeFile{path: path, turn: f.Turn, workspace: f.Workspace}}
		for _, m := range f.Members {
			t.members[m.PID] = m.Start
		}
		all = append(all, &SavedTree{Turn: f.Turn, Workspace: f.Workspace, tree: t})
		minStart = min(minStart, f.Root.Start)
	}
	if len(all) == 0 {
		return nil, nil
	}
	ps, err := procTable(minStart)
	if err != nil {
		return nil, errTreesUnread
	}
	var out []*SavedTree
	for _, s := range all {
		s.tree.mu.Lock()
		s.widened = s.tree.update(ps)
		n := len(s.tree.members)
		s.tree.mu.Unlock()
		if n == 0 {
			_ = os.Remove(s.tree.file.path)
			continue
		}
		out = append(out, s)
	}
	return out, nil
}
