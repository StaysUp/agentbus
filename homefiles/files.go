package homefiles

// An agent's files: what the agent's own row on control gives it (agents'
// files), its instruction file and its skills among them, written into its home
// on a runner, under its tool's config folder. Control owns them and the home
// holds a copy: at each turn's start the runner makes the home's files what
// control's are. Before it puts a file where something else is, it moves that to
// KeptDir in the home, outside the folder the tool reads, and never writes over
// it. A record outside the home holds the hash of each file as the runner wrote
// it, so a file the home changed is told from one only control changed, which
// needs no keeping, and a file that is as control has it is not fetched again.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// File is one of an agent's files as control names it: the SHA-256 of its bytes,
// in lowercase hex, and their count. Its bytes are in control's file store.
type File struct {
	Hash string `json:"hash" doc:"The SHA-256 of its bytes, 64 lowercase hex digits."`
	Size int64  `json:"size" doc:"Its size in bytes."`
}

// FileOf is the file that holds b.
func FileOf(b []byte) File { return File{Hash: hashOf(b), Size: int64(len(b))} }

// The limits of an agent's files: MaxFiles in number, MaxFileBytes for one and
// MaxFilesBytes in all, in bytes.
const (
	MaxFiles      = 2000
	MaxFileBytes  = 1 << 20
	MaxFilesBytes = 16 << 20
)

// KeptDir is the folder in an agent's home that holds what was at a file's place
// and was not the runner's: <n>/<its path in the home>, n higher the later it was
// moved. MaxKept bounds them: past it the oldest go, but none that this start
// kept. The home's own removal takes them all.
const (
	KeptDir = "memory-kept"
	MaxKept = 100
)

// FilesError is why an agent's files could not be written. Its text is fixed
// wording, safe to show.
type FilesError struct{ Why string }

func (e *FilesError) Error() string { return "the agent's files could not be written: " + e.Why }

// Why a set of files is over a limit.
const (
	TooMany    = "an agent holds at most 2,000 files"
	FileTooBig = "a file is at most 1 MiB (1048576 bytes)"
	AllTooBig  = "an agent's files are at most 16 MiB (16777216 bytes) in all"
)

// CheckFiles says what is wrong with files as an agent's, or "": the limits, and
// paths of the one shape (pathWhy). No two may need one place (place), nor may a
// file be another's folder. Which paths a tool takes is its registry entry's to
// say (harness.Info.TakesFile).
func CheckFiles(files map[string]File) string {
	if len(files) > MaxFiles {
		return TooMany
	}
	var total int64
	for p, f := range files {
		if why := pathWhy(p); why != "" {
			return why
		}
		if f.Size < 0 || f.Size > MaxFileBytes {
			return FileTooBig
		}
		if !isHash(f.Hash) {
			return "a file is named by the SHA-256 of its bytes"
		}
		total += f.Size
	}
	if total > MaxFilesBytes {
		return AllTooBig
	}
	at := map[string]bool{}
	for p := range files {
		if at[place(p)] {
			return "two files have one path, but for the case of its letters or how their accents are stored"
		}
		at[place(p)] = true
	}
	for p := range at {
		for d := path.Dir(p); d != "."; d = path.Dir(d) {
			if at[d] {
				return "a file's path is the folder of another's"
			}
		}
	}
	return ""
}

// place is what paths that one disk may take for one file have in common: Unicode's
// full case folding and one form of each accent, so S.md is ſ.md, σ.md is ς.md, and
// an é is one letter or two. A disk may hold two of them apart; they are refused all
// the same, so an agent's files are the same on every machine.
func place(p string) string {
	return norm.NFC.String(cases.Fold().String(norm.NFD.String(p)))
}

// pathWhy says what is wrong with p as the path of an agent's file, or "".
func pathWhy(p string) string {
	const shape = "a file's path is relative, at most 200 bytes, and has no part that is empty, starts with a dot or is .., such as CLAUDE.md or skills/review/SKILL.md"
	if p == "" || len(p) > 200 || !utf8.ValidString(p) || strings.ContainsAny(p, "\\\x00\r\n") {
		return shape
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || strings.HasPrefix(part, ".") {
			return shape
		}
	}
	return ""
}

// isHash says h is a SHA-256 in lowercase hex.
func isHash(h string) bool {
	raw, err := hex.DecodeString(h)
	return err == nil && len(raw) == sha256.Size && strings.ToLower(h) == h
}

// Placed is what WriteFiles did in a home: the files it wrote, relative to the
// config folder, and where it put what it kept, relative to the home.
type Placed struct{ Written, Kept []string }

// WriteFiles makes the agent's files under dir (the tool's config folder,
// relative to home) what files say, and writes record, the runner's record of
// them, outside the home. Run at the start of each turn, with the agent's home
// lock held. A turn of the agent may run meanwhile, and reads the earlier file
// or the new one, whole.
//
// get answers the bytes of a hash, from control's store; its error's text is
// fixed wording. It is asked only for a file that must be written, once for each
// hash, and before anything in the home changes: one it cannot give leaves the
// home as it was.
//
// A file is written when the home does not hold it as the runner wrote it. What
// was there, a link or a folder too, or a link or file where a folder on its way
// belongs, is moved to KeptDir, unless it is the runner's own file, unchanged. A
// file the runner wrote that files no longer name leaves the config folder by the
// same rule, and each folder that is empty without it goes too. A file it has no record of is not looked at. Files under another
// tool's config folder are left to that tool's turns.
//
// A record's line proves the runner wrote a file, so one that is not a hash
// and a path proves nothing, and the file it meant is taken for the home's.
//
// A file is written read-only, so a tool's plain write fails where the agent
// sees it. Nothing rests on that: the agent's user can change the mode, or
// rename another file over it.
//
// Every step goes through an os.Root at home, so a link there never leads out
// of it. remove removes a folder in a root with all it holds. Placed is what
// was done, with an error too.
func WriteFiles(home, dir, record string, files map[string]File, get func(hash string) ([]byte, error), remove func(r *os.Root, name string) error) (Placed, error) {
	if why := CheckFiles(files); why != "" {
		return Placed{}, &FilesError{Why: why}
	}
	dir = filepath.Clean(dir)
	if dir == "." || filepath.IsAbs(dir) || !underHome(dir) {
		return Placed{}, &FilesError{Why: "the tool keeps no config folder in the agent's home"}
	}
	b, err := readRecord(record)
	if err != nil {
		return Placed{}, &FilesError{Why: "the record of the files written earlier could not be read"}
	}
	root, err := os.OpenRoot(home)
	if err == nil {
		defer root.Close()
		err = root.MkdirAll(dir, 0o700)
	}
	if err != nil {
		return Placed{}, &FilesError{Why: "the tool's config folder in the agent's home could not be opened"}
	}
	w := &writer{root: root, dir: dir, ours: parseRecord(b), want: map[string]string{}, get: get, got: map[string][]byte{}}
	for p, f := range files {
		w.want[filepath.Join(dir, p)] = f.Hash
	}
	if why := w.fetch(); why != "" {
		return Placed{}, &FilesError{Why: why}
	}
	// The files first, the record after: it names only what was written, so what was
	// in the home before is never taken for the runner's. Stopped between the two, a
	// file the runner wrote is not known as its own: taken out on control, it stays
	// in the home.
	why := w.all(files)
	if now := formatRecord(w.ours); !bytes.Equal(now, b) {
		if err := writeRecord(record, now); err != nil && why == "" {
			why = "the record of the files written could not be kept"
		}
	}
	w.unfold()
	w.tidy(remove)
	if why != "" {
		return w.did, &FilesError{Why: why}
	}
	return w.did, nil
}

// writer is one WriteFiles. Every path in it is relative to the home.
type writer struct {
	root *os.Root
	dir  string
	ours map[string]string // each file the runner wrote, to its hash
	want map[string]string // each file control has now, to its hash
	get  func(hash string) ([]byte, error)
	got  map[string][]byte // the bytes of every file in want once fetch is done, by hash
	did  Placed
	gone []string // the files taken out of the config folder, control having none there now
}

// fetch has the bytes of every file before the home changes, and answers why it
// could not, or "". Those of a file the home holds as control has it are read there:
// a turn that runs may change it before put comes to it.
func (w *writer) fetch() string {
	for _, name := range slices.Sorted(maps.Keys(w.want)) {
		at, err := w.blocked(name)
		if err == nil && at == "" && w.ours[name] == w.want[name] {
			if b, h := w.read(name); h == w.want[name] {
				w.got[h] = b
				continue
			}
		}
		if _, err := w.bytes(w.want[name]); err != nil {
			return err.Error()
		}
	}
	return ""
}

// bytes are those of hash, checked against it.
func (w *writer) bytes(hash string) ([]byte, error) {
	if b, ok := w.got[hash]; ok {
		return b, nil
	}
	b, err := w.get(hash)
	if err != nil {
		return nil, err
	}
	if len(b) > MaxFileBytes || hashOf(b) != hash {
		return nil, errors.New("what came for one of them is not that file")
	}
	w.got[hash] = b
	return b, nil
}

// holds says the home has the file at name as the runner wrote it, and as
// control has it now.
func (w *writer) holds(name string) bool {
	return w.ours[name] == w.want[name] && w.hash(name) == w.want[name]
}

// all takes away what control no longer has, then writes what it has. It
// answers why it stopped, or "".
func (w *writer) all(files map[string]File) string {
	for _, name := range slices.Sorted(maps.Keys(w.ours)) {
		if _, ok := w.want[name]; ok || !strings.HasPrefix(name, w.dir+string(filepath.Separator)) {
			continue
		}
		if at, err := w.blocked(name); err != nil {
			return "a file control no longer has could not be looked at"
		} else if at == "" {
			if err := w.take(name); err != nil {
				return "a file control no longer has could not be moved to " + KeptDir
			}
			w.gone = append(w.gone, name)
		}
		delete(w.ours, name)
	}
	for _, p := range slices.Sorted(maps.Keys(files)) {
		wrote, err := w.put(filepath.Join(w.dir, p))
		if err != nil {
			return "one could not be written, or what was at its place could not be moved to " + KeptDir
		}
		if wrote {
			w.did.Written = append(w.did.Written, p)
		}
	}
	return ""
}

// unfold removes the folders that held the files taken out, each only when it is
// empty now, up to the config folder: a tool may list an empty skill's folder as a
// skill. A folder that holds anything stays, and so does a link.
func (w *writer) unfold() {
	for _, name := range w.gone {
		for d := filepath.Dir(name); d != w.dir && d != "."; d = filepath.Dir(d) {
			fi, err := w.root.Lstat(d)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil || !fi.IsDir() || w.root.Remove(d) != nil {
				break
			}
		}
	}
}

// put makes the file at name control's, and says whether it had to. It is
// written whole in a slot first. Nothing at name: it is linked there, which
// fails when something has come there meanwhile. Something: the two change
// places in one step, so a turn that reads name finds one or the other, and
// the slot holds what was there. A disk that cannot do that has it moved first.
func (w *writer) put(name string) (bool, error) {
	for {
		at, err := w.blocked(name)
		if err != nil {
			return false, err
		}
		if at == "" {
			break
		}
		if err := w.take(at); err != nil {
			return false, err
		}
	}
	if w.holds(name) {
		return false, nil
	}
	b, err := w.bytes(w.want[name])
	if err != nil {
		return false, err
	}
	if err := w.root.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return false, err
	}
	slot, err := w.slot(name)
	if err != nil {
		return false, err
	}
	f, err := w.root.OpenFile(slot, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o400)
	if err != nil {
		w.drop(slot)
		return false, err
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	// More than one try is for a disk with no swap, where a turn may fill the
	// place again once it is emptied. Each of those is kept, so MaxKept ends it.
	for try := 0; err == nil && try < MaxKept; try++ {
		err = w.root.Link(slot, name)
		if err == nil {
			w.drop(slot)
			w.ours[name] = w.want[name]
			return true, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			break
		}
		w.openUp(name)
		if exchange(w.root, slot, name) == nil {
			w.settle(slot, name)
			w.ours[name] = w.want[name]
			return true, nil
		}
		err = w.take(name)
	}
	w.drop(slot)
	if err == nil {
		err = fs.ErrExist
	}
	return false, err
}

// take moves what is at name to a slot, and keeps it there unless it is the
// runner's. Nothing there is no error.
func (w *writer) take(name string) error {
	if _, err := w.root.Lstat(name); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	slot, err := w.slot(name)
	if err != nil {
		return err
	}
	w.openUp(name)
	if err := w.root.Rename(name, slot); err != nil {
		w.drop(slot)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	w.settle(slot, name)
	return nil
}

// settle decides on what slot holds, which was at name: the runner's own file,
// as it wrote it or as control has it, goes, and anything else is kept.
func (w *writer) settle(slot, name string) {
	if h := w.hash(slot); h != "" && (h == w.ours[name] || h == w.want[name]) {
		w.drop(slot)
		return
	}
	w.did.Kept = append(w.did.Kept, filepath.ToSlash(slot))
}

// slot is a free place in KeptDir for what is at name, its folders made.
func (w *writer) slot(name string) (string, error) {
	if err := w.root.MkdirAll(KeptDir, 0o700); err != nil {
		return "", err
	}
	w.openUp(KeptDir)
	nums, err := w.slots()
	if err != nil {
		return "", err
	}
	n := 1
	if len(nums) > 0 {
		n = nums[len(nums)-1] + 1
	}
	at := filepath.Join(KeptDir, strconv.Itoa(n))
	if err := w.root.Mkdir(at, 0o700); err != nil {
		return "", err
	}
	at = filepath.Join(at, name)
	return at, w.root.MkdirAll(filepath.Dir(at), 0o700)
}

// slots are the numbers in KeptDir, lowest first. Another name there is none.
func (w *writer) slots() (nums []int, err error) {
	d, err := w.root.Open(KeptDir)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	names, err := d.Readdirnames(-1)
	for _, s := range names {
		if n, err := strconv.Atoi(s); err == nil && n > 0 && n < 1<<30 && strconv.Itoa(n) == s {
			nums = append(nums, n)
		}
	}
	slices.Sort(nums)
	return nums, err
}

// drop removes the file at slot and the folders made for it, each only when it
// is empty.
func (w *writer) drop(slot string) {
	for p := slot; p != KeptDir && p != "."; p = filepath.Dir(p) {
		_ = w.root.Remove(p)
	}
}

// tidy removes the oldest of what is kept past MaxKept, when this start kept
// something, and KeptDir when it is empty. What cannot be removed waits for
// the next time.
func (w *writer) tidy(remove func(r *os.Root, name string) error) {
	if fi, err := w.root.Lstat(KeptDir); err != nil || !fi.IsDir() {
		return
	}
	if len(w.did.Kept) == 0 {
		_ = w.root.Remove(KeptDir)
		return
	}
	nums, err := w.slots()
	most := max(MaxKept, len(w.did.Kept))
	if err != nil || len(nums) <= most {
		return
	}
	kept, err := w.root.OpenRoot(KeptDir)
	if err != nil {
		return
	}
	defer kept.Close()
	for _, n := range nums[:len(nums)-most] {
		_ = remove(kept, strconv.Itoa(n))
	}
}

// blocked is the first link or file where a folder on the way from the config
// folder to name belongs, or "". Each folder there, the config folder first, is
// opened up (openUp) before anything in it is looked at.
func (w *writer) blocked(name string) (string, error) {
	rel, err := filepath.Rel(w.dir, filepath.Dir(name))
	if err != nil {
		return "", err
	}
	at := w.dir
	w.openUp(at)
	if rel == "." {
		return "", nil
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		at = filepath.Join(at, part)
		fi, err := w.root.Lstat(at)
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if !fi.IsDir() {
			return at, nil
		}
		w.openUp(at)
	}
	return "", nil
}

// openUp lets the owner write in the folder at name again, so what it holds,
// and the folder, can be moved. Anything else is left as it is.
func (w *writer) openUp(name string) {
	if fi, err := w.root.Lstat(name); err == nil && fi.IsDir() && fi.Mode().Perm()&0o700 != 0o700 {
		_ = w.root.Chmod(name, 0o700)
	}
}

// hash is the hash of the file at name, as read has it.
func (w *writer) hash(name string) string {
	_, h := w.read(name)
	return h
}

// read is the bytes of the file at name and their hash, which is "" for anything
// that is no file the runner could have written: a link, a folder, one too big or
// one it cannot read.
func (w *writer) read(name string) ([]byte, string) {
	if fi, err := w.root.Lstat(name); err != nil || !fi.Mode().IsRegular() || fi.Size() > MaxFileBytes {
		return nil, ""
	}
	f, err := w.root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, ""
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil || len(b) > MaxFileBytes {
		return nil, ""
	}
	return b, hashOf(b)
}

func hashOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// swap is swapNames; a test puts one that cannot in its place.
var swap = swapNames

// exchange makes the files at a and b in root change places, in one step.
func exchange(root *os.Root, a, b string) error {
	da, err := root.Open(filepath.Dir(a))
	if err != nil {
		return err
	}
	defer da.Close()
	db, err := root.Open(filepath.Dir(b))
	if err != nil {
		return err
	}
	defer db.Close()
	return swap(int(da.Fd()), filepath.Base(a), int(db.Fd()), filepath.Base(b))
}

// parseRecord reads the record: a line for each file the runner wrote, its
// hash, a space and its path from the home. Any other line proves
// nothing of a file, and is left out.
func parseRecord(b []byte) map[string]string {
	out := map[string]string{}
	for line := range strings.Lines(string(b)) {
		h, name, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		if raw, err := hex.DecodeString(h); err != nil || len(raw) != sha256.Size || !underHome(name) || filepath.Clean(name) != name {
			continue
		}
		out[name] = h
	}
	return out
}

func formatRecord(ours map[string]string) []byte {
	var b bytes.Buffer
	for _, name := range slices.Sorted(maps.Keys(ours)) {
		b.WriteString(ours[name] + " " + name + "\n")
	}
	return b.Bytes()
}
