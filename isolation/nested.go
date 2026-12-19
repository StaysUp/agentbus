package isolation

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/staysup/agentbus/workspace"
)

// A committed repo inside a copy's folder is a repo the person keeps there: a
// vendored library, a submodule, or one of several projects under one folder.
// `git add` records a folder that holds its own .git as a commit pointer only
// (a gitlink), so a turn's edits inside it never reached a changeset, Review
// or Apply, and nothing said so (measured 2026-11-23).
//
// A copy made since 0.6.6 (Space.Nested) does not use `git add`. One rule
// decides what it records, the same at every checkpoint and on both sides of
// an update: every file under its top, a nested repo's included, except a .git
// (file or folder, in any case: isDotGit) at any depth and what git says is
// not the work, and a file
// the record already holds stays held while it is there, as git never ignores
// a tracked file. Since 0.6.7 git is asked at every checkpoint, of the repo
// that owns each path (gitwork.go): what it tracks is the work, and its own
// rules alone say what else is left out. A held or tracked file is found by
// the disk, under the name the folder lists it by (spelled), so neither case
// nor Unicode form can hide it. The list is made by our own walk
// (walkTree), which never follows a symbolic link and asks git only which
// paths its rules ignore (check-ignore --no-index); git then hashes and records
// what changed (diff-files, update-index), and never records a path beyond a
// link. A restore resets the record (reset --hard writes every file, a nested
// repo's too) and then removes by the same walk what the record does not hold
// (cleanTree), never a .git: a repo's own history is never touched.

// stageTree records the files of the folder workTree into the index indexFile
// (the copy's own when empty) by the one rule above. rules is git's answer,
// asked as the walk goes, of which files there are the work (gitwork.go).
//
// leave is what the walk leaves out, with all it holds: the copy's opaque
// folders as they are found under workTree (Space.leaveIn).
//
// workTree is read only through an os.Root opened on it, and git never opens
// a file of it: each file to record is read here (workspace.OpenIn, a link by
// its target, never followed), its bytes go to git's fast-import, and the
// index is set from the ids (update-index --index-info), with an empty
// folder of the runner's own as git's work tree. Which files changed since
// the last stage is told by the stat record kept beside the index
// (stageStat), not by git's look at the folder.
func (s *Space) stageTree(ctx context.Context, workTree, indexFile string, rules treeRules, held map[string]bool, leave workspace.Leave) error {
	// Every change goes into a copy of the index, put in place only once all
	// are made: a stop or a failure part way leaves the index as it was, never
	// with removals made and additions not.
	real := indexFile
	if real == "" {
		real = filepath.Join(s.gitShadowDir(), "index")
	}
	rt, err := os.OpenRoot(workTree)
	if err != nil {
		return errNotRead
	}
	defer rt.Close()
	if err := os.MkdirAll(s.state(), 0o700); err != nil {
		return err
	}
	none, err := os.MkdirTemp(s.state(), ".stage-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(none)
	work := real + ".agentbus-stage"
	if err := copyIndex(real, work); err != nil {
		return err
	}
	defer os.Remove(work)
	indexFile = work
	out, _, _, err := s.runGitFull(ctx, none, indexFile, "ls-files", "-s", "-z")
	if err != nil {
		return gitErr(ctx)
	}
	tracked := map[string]string{} // path: "<mode> <id>"
	for _, l := range strings.Split(string(out), "\x00") {
		meta, p, ok := strings.Cut(l, "\t")
		if !ok || p == "" {
			continue
		}
		f := strings.Fields(meta)
		if len(f) == 3 {
			tracked[p] = f[0] + " " + f[1]
		}
	}
	// What the record holds is what the latest checkpoint holds (held) and
	// what the index holds: an index a stop left behind cannot make a held file
	// look new, and so ignored. Each is found where the disk has it and named
	// as the folder lists it (spelled), so the rules never leave one out: a
	// file leaves the record only when the disk no longer has it. What each
	// repo in the tree tracks now is added as the walk finds the repo.
	want := map[string]bool{}
	for p := range held {
		want[p] = true
	}
	for p := range tracked {
		want[p] = true
	}
	keep, err := spelled(rt, want)
	if err != nil {
		return err
	}
	taken := time.Now().UnixNano()
	listed, _, _, err := walkTree(ctx, rt, rules, keep, leave)
	if err != nil {
		return err
	}
	afterWalk()
	// What the index holds that the folder does not list by that name: gone,
	// or now spelt another way (added under the listing's name).
	var remove []string
	for p := range tracked {
		if !listed[p] {
			remove = append(remove, p)
		}
	}
	// What is held unchanged since it was staged keeps its entry: the file
	// is the one the stat record saw, by the rule every checkpoint keeps a
	// hash by (workspace.Keeps). Any other file is read again.
	was := readStageStat(real)
	next := stageStat{Taken: taken, Files: map[string]stageFile{}}
	var add []string
	for p := range listed {
		fi, err := rt.Lstat(p)
		if err != nil && goneSince(rt, p, err) {
			continue // gone since the walk: not recorded, and not held
		}
		if err != nil {
			return errNotRead
		}
		if old, ok := was.Files[p]; ok && tracked[p] == old.Entry &&
			workspace.Keeps(workspace.File{Size: old.Size, Mode: old.Mode, ModTime: old.ModTime}, fi, was.Taken) {
			next.Files[p] = old
			continue
		}
		add = append(add, p)
	}
	sort.Strings(add)
	sort.Strings(remove)
	staged, err := s.stageFiles(ctx, rt, none, add)
	if err != nil {
		return err
	}
	var info strings.Builder
	for _, p := range add {
		f, ok := staged[p]
		if !ok {
			// Gone, or no longer the file the walk found, since: the index
			// keeps what it held, and the next stage reads it again.
			continue
		}
		next.Files[p] = f
		mode, id, _ := strings.Cut(f.Entry, " ")
		info.WriteString(mode + " " + id + "\t" + p + "\x00")
	}
	if len(remove) > 0 {
		if err := s.gitStdinIn(ctx, none, indexFile, strings.Join(remove, "\x00")+"\x00", "update-index", "--force-remove", "-z", "--stdin"); err != nil {
			return err
		}
	}
	if info.Len() > 0 {
		if err := s.gitStdinIn(ctx, none, indexFile, info.String(), "update-index", "--add", "-z", "--index-info"); err != nil {
			return err
		}
	}
	if _, err := os.Stat(work); errors.Is(err, fs.ErrNotExist) {
		return nil // nothing held and nothing to hold: there is no index yet
	}
	if err := writeStageStat(real, next); err != nil {
		return err
	}
	return os.Rename(work, real)
}

// stageStat is what a stage saw of each file it recorded: its size, mode,
// modification time and index entry, and when the stage began. A file whose
// entry is still that and that Keeps says is unchanged is not read again.
// It is kept beside the index (statFile), and is only ever a hint: a file it
// does not vouch for is read.
type stageStat struct {
	Taken int64                `json:"taken"`
	Files map[string]stageFile `json:"files"`
}

type stageFile struct {
	Size    int64       `json:"size"`
	Mode    fs.FileMode `json:"mode"`
	ModTime int64       `json:"mtime"`
	Entry   string      `json:"entry"` // "<git mode> <id>"
}

func statFile(index string) string { return index + ".agentbus-stat" }

func readStageStat(index string) stageStat {
	var st stageStat
	if b, err := os.ReadFile(statFile(index)); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	if st.Files == nil {
		st.Files = map[string]stageFile{}
	}
	return st
}

// writeStageStat writes st beside index, before the index is put in place:
// a stop between the two leaves a record whose entries the old index does
// not match, so it vouches for nothing.
func writeStageStat(index string, st stageStat) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writeFileAtomic(statFile(index), b)
}

// inMemory is the largest file stageFiles reads into memory; a bigger one is
// cloned into the runner's own folder first, so what is sent is one fixed
// content whatever happens to the file while it is read.
const inMemory = 8 << 20

// afterWalk is called once a stage has listed the copy, before it looks at
// what it listed. Tests set it to change the copy at that moment.
var afterWalk = func() {}

// goneSince says whether err, from looking up p in rt, means p is no longer
// what the walk listed: it or a folder above it went, or a folder above it
// is now a file or a link. Any other error (a folder made unreadable) is a
// failure, never a file to leave as it was.
func goneSince(rt *os.Root, p string, err error) bool {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return true
	}
	for d := path.Dir(p); d != "." && d != "/"; d = path.Dir(d) {
		fi, err := rt.Lstat(d)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || (err == nil && !fi.IsDir()) {
			return true
		}
	}
	return false
}

// stageFiles reads each of paths through rt, as it is now, and writes it
// into the private repo's objects by git's fast-import (one pack for all of
// them, as staging does: gitshadow.go staging). It answers, for each file it
// read, what the stat record keeps of it. A path gone, or no longer the file
// its Lstat found, is left out. none is an empty folder of the runner's own,
// git's work tree.
func (s *Space) stageFiles(ctx context.Context, rt *os.Root, none string, paths []string) (map[string]stageFile, error) {
	out := map[string]stageFile{}
	if len(paths) == 0 {
		return out, nil
	}
	fo, _, _, err := s.runGitFull(ctx, none, "", "rev-parse", "--show-object-format")
	if err != nil {
		return nil, gitErr(ctx)
	}
	sha256Repo := strings.TrimSpace(string(fo)) == "sha256"
	// fast-import unpacks fewer objects than its unpackLimit (100) into
	// loose files, a file event each: one blob is a pack too.
	cmd := privateGit(ctx, append(s.gitBaseArgsWT(none), "-c", "fastimport.unpackLimit=1", "fast-import", "--quiet")...)
	cmd.Dir = none
	cmd.Env = sealedGitEnv()
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, errGit
	}
	if err := cmd.Start(); err != nil {
		return nil, errGit
	}
	w := bufio.NewWriterSize(in, 1<<20)
	failed := func(err error) (map[string]stageFile, error) {
		in.Close()
		_ = cmd.Wait()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return failed(err)
		}
		beforeRead(p)
		fi, err := rt.Lstat(p)
		if err != nil {
			if goneSince(rt, p, err) {
				continue
			}
			return failed(errNotRead)
		}
		var mode string
		var size int64
		var body io.Reader
		var done func()
		switch {
		case fi.Mode()&fs.ModeSymlink != 0:
			target, err := rt.Readlink(p)
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.EINVAL) {
				continue // gone, or no longer a link
			}
			if err != nil {
				return failed(errNotRead)
			}
			mode, size, body = "120000", int64(len(target)), strings.NewReader(target)
		case fi.Mode().IsRegular():
			mode = "100644"
			if fi.Mode()&0o100 != 0 {
				mode = "100755" // git's own rule: the owner's bit says executable
			}
			b, sz, cleanup, err := s.fixedContent(ctx, rt, p, fi)
			if workspace.Stopped(err) {
				return failed(err)
			}
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, workspace.ErrChanged) {
				continue // gone, or replaced, since the walk: read next time
			}
			if err != nil {
				// A file there that cannot be read is not known: nothing is
				// recorded rather than its old content kept as if current.
				return failed(errNotRead)
			}
			body, size, done = b, sz, cleanup
		default:
			continue // a folder or a device now: not a file of the work
		}
		h := sha1.New()
		if sha256Repo {
			h = sha256.New()
		}
		fmt.Fprintf(h, "blob %d\x00", size)
		fmt.Fprintf(w, "blob\ndata %d\n", size)
		n, err := io.Copy(io.MultiWriter(w, h), body)
		if done != nil {
			done()
		}
		if err != nil || n != size {
			return failed(errNotRead)
		}
		if _, err := w.WriteString("\n"); err != nil {
			return failed(errGit)
		}
		out[p] = stageFile{Size: fi.Size(), Mode: fi.Mode(), ModTime: fi.ModTime().UnixNano(), Entry: mode + " " + hex.EncodeToString(h.Sum(nil))}
	}
	if err := w.Flush(); err != nil {
		return failed(errGit)
	}
	if err := in.Close(); err != nil {
		return failed(errGit)
	}
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errGit
	}
	return out, nil
}

// fixedContent is the content of the regular file p of rt, whose Lstat is
// fi, as one fixed body: read into memory when small, else cloned into the
// runner's own folder from the open file (cloneFrom) and read from there.
// Either way it is the file fi found, never what a link or a swapped folder
// leads to (workspace.OpenIn). done removes what it made.
func (s *Space) fixedContent(ctx context.Context, rt *os.Root, p string, fi fs.FileInfo) (io.Reader, int64, func(), error) {
	f, err := workspace.OpenIn(rt, p, fi)
	if err != nil {
		return nil, 0, nil, err
	}
	defer f.Close()
	if fi.Size() <= inMemory {
		b, err := io.ReadAll(io.LimitReader(f, inMemory+1))
		if err != nil {
			return nil, 0, nil, err
		}
		if len(b) > inMemory {
			return nil, 0, nil, errNotRead
		}
		return bytes.NewReader(b), int64(len(b)), nil, nil
	}
	tmp, err := os.CreateTemp(s.state(), ".stage-blob-")
	if err != nil {
		return nil, 0, nil, err
	}
	name := tmp.Name()
	tmp.Close()
	os.Remove(name) // a clone needs a name that is free
	if err := cloneFrom(ctx, f, name, 0o600); err != nil {
		os.Remove(name)
		return nil, 0, nil, err
	}
	c, err := os.Open(name)
	if err != nil {
		os.Remove(name)
		return nil, 0, nil, err
	}
	ci, err := c.Stat()
	if err != nil {
		c.Close()
		os.Remove(name)
		return nil, 0, nil, err
	}
	return c, ci.Size(), func() { c.Close(); os.Remove(name) }, nil
}

// copyIndex copies the index file src to dst, or leaves dst absent when src
// is (a repo with no index yet). The copy keeps src's modification time: git
// tells a file changed in the same second as the index was written by that
// time (racy-git), and a newer time would let such a change go unseen.
func copyIndex(src, dst string) error {
	os.Remove(dst)
	fi, err := os.Stat(src)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.WriteFile(dst, b, 0o600); err != nil {
		return err
	}
	return os.Chtimes(dst, fi.ModTime(), fi.ModTime())
}

// headFiles are the files the copy's latest checkpoint holds (HEAD's tree),
// by slash path; none before the first.
func (s *Space) headFiles(ctx context.Context) map[string]bool {
	out := map[string]bool{}
	b, _, code, _ := s.runGit(ctx, "ls-tree", "-r", "-z", "--name-only", "HEAD")
	if code != 0 {
		return out
	}
	for _, p := range strings.Split(string(b), "\x00") {
		if p != "" {
			out[p] = true
		}
	}
	return out
}

// cleanTree removes from the copy what its index (just reset to a checkpoint)
// does not hold, by the same walk stageTree lists from: each file, then each
// folder left empty, deepest first. What the rules leave out stays (a discard
// does not rebuild node_modules), and so does every .git: a nested repo keeps
// its own history, whichever turn made it.
func (s *Space) cleanTree(ctx context.Context) error {
	w, err := s.copyWork(ctx)
	if err != nil {
		return err
	}
	defer w.close()
	// The copy is a folder a turn wrote: listed and removed from through an
	// os.Root, so no removal reaches through a link out of it.
	rt, err := os.OpenRoot(s.Dir)
	if err != nil {
		return err
	}
	defer rt.Close()
	listed, dirs, _, err := walkTree(ctx, rt, w, nil, s.leaveIn(""))
	if err != nil {
		return err
	}
	out, err := s.shadowGit(ctx, "ls-files", "-z")
	if err != nil {
		return err
	}
	tracked := map[string]bool{}
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			tracked[p] = true
		}
	}
	for p := range listed {
		if !tracked[p] {
			if err := rt.Remove(p); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(dirs)))
	for _, d := range dirs {
		// Only an empty folder goes; one holding a .git, an ignored file or a
		// held file is not empty and stays.
		_ = rt.Remove(d)
	}
	return nil
}

// checkIgnore runs git check-ignore --no-index over paths with the given git
// arguments and answers the ignored ones. Exit 1 is "none ignored".
func checkIgnore(ctx context.Context, base []string, workTree string, paths []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(paths) == 0 {
		return out, nil
	}
	cmd := privateGit(ctx, append(base, "check-ignore", "--no-index", "-z", "--stdin")...)
	cmd.Dir = workTree
	// check-ignore takes no literal pathspecs, so it gets plain ones, each
	// behind ./ so a name that begins with pathspec magic (":(top)x") is read
	// as a name; it answers each path as it was given.
	env := sealedGitEnv()
	for i, kv := range env {
		if kv == "GIT_LITERAL_PATHSPECS=1" {
			env[i] = "GIT_LITERAL_PATHSPECS=0"
		}
	}
	cmd.Env = env
	var in strings.Builder
	for _, p := range paths {
		in.WriteString("./" + p + "\x00")
	}
	cmd.Stdin = strings.NewReader(in.String())
	var b bytes.Buffer
	cmd.Stdout = &b
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 1 {
			return nil, gitErr(ctx)
		}
	}
	for _, p := range strings.Split(b.String(), "\x00") {
		if p != "" {
			out[strings.TrimPrefix(p, "./")] = true
		}
	}
	return out, nil
}

// walkTree lists the files under root by the one rule: regular files and
// symbolic links (never followed), at any depth, nested repos' included, but
// no .git and nothing the rules leave out, a folder they leave out not entered.
// It answers the files, the folders it entered, and the folders that hold a
// .git (nested repos), by slash path. As it lists each folder it tells rules
// whether a .git is there, and keeps whatever the repo there tracks, the
// folders on the way to it entered. The rules are asked once per depth, for
// every entry of that depth at once. A folder that cannot be read fails the
// walk: its files are not gone, so they must not be recorded as removed. Only
// a folder that is gone by the time it is read (a turn removed it) is skipped,
// and each path leave holds, with all it holds, is never listed (the copy's
// opaque folders, Space.Opaque).
//
// rt is the tree, read through its os.Root: a folder swapped for a link while
// it is walked is never followed out of it.
func walkTree(ctx context.Context, rt *os.Root, rules treeRules, held map[string]bool, leave workspace.Leave) (map[string]bool, []string, []string, error) {
	// A folder on the way to a kept file is entered, whatever the rules say.
	keep, keepDirs := map[string]bool{}, map[string]bool{}
	hold := func(m map[string]bool) {
		for p := range m {
			keep[p] = true
			for d := path.Dir(p); d != "."; d = path.Dir(d) {
				keepDirs[d] = true
			}
		}
	}
	hold(held)
	files := map[string]bool{}
	var dirs, repos []string
	level := []string{""}
	for len(level) > 0 {
		var ask []string
		type entry struct {
			rel string
			dir bool
		}
		var entries []entry
		for _, d := range level {
			des, err := readDirIn(rt, d)
			if err != nil {
				if d != "" && errors.Is(err, fs.ErrNotExist) {
					continue // gone while walked: nothing to list
				}
				return nil, nil, nil, errNotRead
			}
			// A repo is here when the disk finds a .git, as git looks it up:
			// on a disk that ignores case, a .GIT is that .git.
			hasGit := false
			for _, de := range des {
				hasGit = hasGit || isDotGit(de.Name())
			}
			hasGit = hasGit && holdsGitIn(rt, d)
			if (hasGit || rules.kept(d)) && d != "" {
				repos = append(repos, d)
			}
			tracked, err := rules.repo(ctx, d, hasGit)
			if err != nil {
				return nil, nil, nil, err
			}
			hold(tracked)
			for _, de := range des {
				if isDotGit(de.Name()) {
					continue
				}
				rel := path.Join(d, de.Name())
				if leave[rel] {
					continue
				}
				switch t := de.Type(); {
				case t.IsDir():
					entries = append(entries, entry{rel, true})
					ask = append(ask, rel+"/")
				case t.IsRegular(), t&fs.ModeSymlink != 0:
					entries = append(entries, entry{rel, false})
					ask = append(ask, rel)
				}
			}
		}
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, err
		}
		ignored, err := rules.ignored(ctx, ask)
		if err != nil {
			return nil, nil, nil, err
		}
		level = level[:0:0]
		for _, e := range entries {
			if e.dir {
				// A folder holding its own .git is a repo: it, not a rule of
				// the repo above, says what in it is the work (gitwork.go),
				// so it is entered before any rule is asked about it.
				if !ignored[e.rel+"/"] || keepDirs[e.rel] || holdsGitIn(rt, e.rel) || rules.kept(e.rel) {
					dirs = append(dirs, e.rel)
					level = append(level, e.rel)
				}
			} else if !ignored[e.rel] || keep[e.rel] {
				files[e.rel] = true
			}
		}
	}
	sort.Strings(repos)
	return files, dirs, repos, nil
}

// holdsGit says whether the folder dir holds a .git (folder or file): a repo
// of its own, a nested one or a submodule. The disk is asked, as git asks it,
// so a .GIT counts where the disk takes it as .git. dir is a folder of the
// person's (enclosing.go); in a tree a turn writes, holdsGitIn.
func holdsGit(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}

// holdsGitIn is holdsGit of the folder dir of rt ("" its top).
func holdsGitIn(rt *os.Root, dir string) bool {
	_, err := rt.Lstat(path.Join(dir, ".git"))
	return err == nil
}

// readDirIn lists the folder dir of rt ("" its top), by the kinds the
// listing gives, through rt.
func readDirIn(rt *os.Root, dir string) ([]fs.DirEntry, error) {
	if dir == "" {
		dir = "."
	}
	f, err := rt.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	des, err := f.ReadDir(-1)
	sort.Slice(des, func(i, j int) bool { return des[i].Name() < des[j].Name() })
	return des, err
}

// isDotGit says whether name is .git in any case. git never records a path
// through such a name, whatever its case and on every disk (its verify_path),
// so none is ever the work, and a walk never lists or removes what one holds.
func isDotGit(name string) bool {
	return workspace.IsDotGit(name)
}

// errSpelling: the disk has a file by a name its folder does not list, and no
// one listed name is another spelling of it, so which file it is is not
// known; nothing is recorded rather than the file taken as gone.
var errSpelling = errors.New("isolation: a file's name could not be matched to how its folder lists it, so nothing was recorded")

// errNotRead: a file or a folder of the copy or of the person's folder could
// not be read, so what it holds is not known; nothing is recorded as
// removed.
var errNotRead = errors.New("isolation: a file or a folder could not be read, so nothing was recorded")

// spelled finds each of paths under root as the folder lists it: the name
// its folder's listing gives the file, and that name only. A name is looked
// up as written first; where the listing has no such name, the disk is asked
// which listed name, another spelling of it (workspace.SameName), is the same
// file (os.SameFile), so a name the disk takes
// as another spelling of it (case on a disk that does not tell case apart,
// composed or decomposed Unicode on one that does not tell them apart) finds
// the file under its listed name, and on a disk that tells them apart finds
// nothing. That is how git, with core.ignorecase and core.precomposeunicode,
// matches its index to a folder, but with the disk's own rule, not a fold of
// ours. Only a regular file or a link counts, reached through real folders,
// never a .git. A path not found is left out; a folder on the way that cannot
// be read is an error, never an absent file.
//
// rt is the tree, looked at through its os.Root.
func spelled(rt *os.Root, paths map[string]bool) (map[string]bool, error) {
	out := map[string]bool{}
	// Each folder's listing, read once: its names in order, and each name's
	// kind as the listing gives it (no look-up of its own).
	type listing struct {
		names []string
		kind  map[string]fs.FileMode
	}
	lists := map[string]*listing{}
	list := func(dir string) (*listing, error) {
		if l, ok := lists[dir]; ok {
			return l, nil
		}
		des, err := readDirIn(rt, dir)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, errNotRead
		}
		l := &listing{kind: map[string]fs.FileMode{}}
		for _, de := range des {
			l.names = append(l.names, de.Name())
			l.kind[de.Name()] = de.Type()
		}
		lists[dir] = l
		return l, nil
	}
	for p := range paths {
		dir, ok := "", true
		parts := strings.Split(p, "/")
		for i, c := range parts {
			l, err := list(dir)
			if err != nil {
				return nil, err
			}
			name := c
			if _, listed := l.kind[c]; !listed {
				// The disk has a name it takes as c, or none. Only a listed
				// name that is another spelling of c may stand in for it
				// (workspace.SameName), and only the one the look-up of c lands
				// on: a hard link under another name is the same file, never
				// the same name. Where the disk has c but no one listed name
				// is that spelling, nothing is recorded rather than the file
				// taken as gone.
				fi, err := rt.Lstat(path.Join(dir, c))
				if err != nil {
					ok = false
					break
				}
				name = ""
				for _, n := range l.names {
					if !workspace.SameName(n, c) {
						continue
					}
					fn, err := rt.Lstat(path.Join(dir, n))
					if err != nil || !os.SameFile(fi, fn) {
						continue
					}
					if name != "" {
						return nil, errSpelling
					}
					name = n
				}
				if name == "" {
					return nil, errSpelling
				}
			}
			if name == "" || isDotGit(name) {
				ok = false
				break
			}
			kind := l.kind[name]
			last := i == len(parts)-1
			if !last && !kind.IsDir() || last && !(kind.IsRegular() || kind&fs.ModeSymlink != 0) {
				ok = false
				break
			}
			dir = path.Join(dir, name)
		}
		if ok {
			out[dir] = true
		}
	}
	return out, nil
}

// reposUnder are the folders under root (not root itself) that hold a .git,
// by slash path, whatever the ignore rules say; links are not followed, and
// root is read through an os.Root, a folder at a time.
func reposUnder(root string) ([]string, error) {
	rt, err := os.OpenRoot(root)
	if err != nil {
		return nil, errNotRead
	}
	defer rt.Close()
	var repos []string
	var walk func(dir *os.Root, rel string) error
	walk = func(dir *os.Root, rel string) error {
		names, err := folderNames(dir)
		if err != nil {
			return errNotRead
		}
		for _, n := range names {
			fi, err := dir.Lstat(n)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return errNotRead
			}
			if isDotGit(n) {
				if rel != "" {
					repos = append(repos, rel)
				}
				continue
			}
			if !fi.IsDir() {
				continue
			}
			sub, err := openSub(dir, n, fi)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return errNotRead
			}
			err = walk(sub, path.Join(rel, n))
			sub.Close()
			if err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(rt, ""); err != nil {
		return nil, err
	}
	sort.Strings(repos)
	return repos, nil
}

// ErrRepoInTheWay: resetting the copy to a checkpoint would write a file where
// the copy holds a nested repo, which would remove the repo and its history.
// Nothing is reset; the person or the agent moves the repo first.
var ErrRepoInTheWay = errors.New("the copy holds a git repository where that state has a file, so going back would remove the repository and its history; move the repository, then try again")

// guardRepos refuses (ErrRepoInTheWay) a reset of the copy to checkpoint name
// when name has a file at the folder of a nested repo the copy holds, or at a
// folder above one: git's reset would remove that folder, its .git with it.
// Every repo counts, an ignored folder's too: the history is the repo's, not
// the record's. The caller made the copy's folders readable first.
func (s *Space) guardRepos(ctx context.Context, name string) error {
	if !s.Nested {
		return nil
	}
	repos, err := reposUnder(s.Dir)
	if err != nil || len(repos) == 0 {
		return err
	}
	out, err := s.shadowGit(ctx, "ls-tree", "-r", "-z", "--name-only", shadowRef(name))
	if err != nil {
		return err
	}
	files := map[string]bool{}
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" {
			files[p] = true
		}
	}
	for _, r := range repos {
		for p := r; p != "." && p != ""; p = path.Dir(p) {
			if files[p] {
				return ErrRepoInTheWay
			}
		}
	}
	return nil
}

// gitStdinIn runs git with stdin fed from in, against workTree and indexFile
// (the copy's own index when empty), accepting only a clean exit.
func (s *Space) gitStdinIn(ctx context.Context, workTree, indexFile, in string, args ...string) error {
	cmd := privateGit(ctx, append(s.gitBaseArgsWT(workTree), args...)...)
	cmd.Dir = workTree
	env := sealedGitEnv()
	if indexFile != "" {
		env = append(env, "GIT_INDEX_FILE="+indexFile)
	}
	cmd.Env = env
	cmd.Stdin = strings.NewReader(in)
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errGit
	}
	return nil
}

// folderIgnores are a copy's built-in ignores: the list every copy leaves out
// at its top, or, for a copy of several folders, at each folder's top, so a
// folder sitting under the copy's top is left the same as a copy of it alone.
func folderIgnores(folders []SpaceFolder) []string {
	if len(folders) == 0 {
		return append([]string(nil), gitBuiltinIgnore...)
	}
	// The top of a copy of several folders holds the folders by name, so the
	// list is anchored at each folder's top only: a folder named build is a
	// folder of the person's, never a build output to leave out.
	var out []string
	for _, f := range folders {
		for _, p := range gitBuiltinIgnore {
			out = append(out, "/"+escapeIgnore(f.Name)+p)
		}
	}
	return out
}

// commonDir is the git folder that holds a repo's config and info: gitdir
// itself, or for a worktree the main repo's, which its commondir file names.
func commonDir(gitdir string) string {
	b, err := os.ReadFile(filepath.Join(gitdir, "commondir"))
	if err != nil {
		return gitdir
	}
	p := strings.TrimSpace(string(b))
	if !filepath.IsAbs(p) {
		p = filepath.Join(gitdir, p)
	}
	return filepath.Clean(p)
}

// globalExcludes is the excludes file git status reads for this user when no
// repo names one: the user's core.excludesFile when set ("" is none), else
// git's default, $XDG_CONFIG_HOME/git/ignore or ~/.config/git/ignore. Read by
// git from the user's own config, the only part of it the private repo reads.
func (s *Space) globalExcludes(ctx context.Context) string {
	cmd := privateGit(ctx, append(s.gitBaseArgs(), "config", "--global", "--get", "--path", "core.excludesFile")...)
	cmd.Dir = s.noWork()
	var env []string
	for _, kv := range sealedGitEnv() {
		if kv != "GIT_CONFIG_GLOBAL=/dev/null" {
			env = append(env, kv)
		}
	}
	cmd.Env = env
	if out, err := cmd.Output(); err == nil {
		return strings.TrimSpace(string(out)) // set: "" says none, as git reads it
	}
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "git", "ignore")
	}
	if h, err := os.UserHomeDir(); err == nil {
		return filepath.Join(h, ".config", "git", "ignore")
	}
	return ""
}

// escapeIgnore escapes a path for a gitignore pattern, so it matches that path
// and nothing else: each glob character, backslash and space is taken as
// itself.
func escapeIgnore(p string) string {
	var b strings.Builder
	for _, r := range p {
		switch r {
		case '\\', '*', '?', '[', ']', ' ', '!', '#':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// cleanCopy removes what the copy holds that its index, just reset to a
// checkpoint, does not: by the one rule for a copy made since 0.6.6
// (cleanTree), else git's clean as always. -ffd: a second -f removes a nested
// repo a dropped turn added, -d empty folders; ignored files stay.
func (s *Space) cleanCopy(ctx context.Context) error {
	if s.Nested {
		return s.cleanTree(ctx)
	}
	_, err := s.gitOnCopy(ctx, "clean", "-q", "-ffd")
	return err
}

// leaveIn is the copy's opaque folders under its folder name, by path from
// that folder ("" for the copy's top): what a walk there leaves out.
func (s *Space) leaveIn(name string) workspace.Leave {
	if name == "" {
		return workspace.LeaveOf(s.Opaque)
	}
	var in []string
	for _, o := range s.Opaque {
		if rest, ok := strings.CutPrefix(o, name+"/"); ok {
			in = append(in, rest)
		}
	}
	return workspace.LeaveOf(in)
}

// spelledAt is spelled of the tree at root, opened as an os.Root.
func spelledAt(root string, paths map[string]bool) (map[string]bool, error) {
	rt, err := os.OpenRoot(root)
	if err != nil {
		return nil, errNotRead
	}
	defer rt.Close()
	return spelled(rt, paths)
}
