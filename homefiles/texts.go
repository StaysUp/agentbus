package homefiles

// An agent's memory files: texts the agent's own fields give (agents'
// memory), written into its home on a runner, under its tool's config
// folder. Control owns them and the home holds a copy: at each turn's start
// the runner makes the home's files what control's are. Before it puts a text
// where something else is, it moves that to KeptDir in the home, outside the
// folder the tool reads, and never writes over it. A record outside the home
// holds the hash of each file as the runner wrote it, so a file the home
// changed is told from one only control changed, which needs no keeping.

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

	"golang.org/x/text/unicode/norm"
)

// MaxTexts bounds an agent's memory files in number, and MaxTextBytes
// their text in all, in bytes.
const (
	MaxTexts     = 20
	MaxTextBytes = 64 << 10
)

// What a start writes may hold one file more than an agent's own memory, its
// tool's instruction file, with as much text again above the agent's own (run's
// toldFile).
const (
	maxWritten      = MaxTexts + 1
	maxWrittenBytes = 2*MaxTextBytes + 4<<10
)

// KeptDir is the folder in an agent's home that holds what was at a memory
// file's place and was not the runner's: <n>/<its path in the home>, n higher
// the later it was moved. MaxKept bounds them: past it the oldest go. The
// home's own removal takes them all.
const (
	KeptDir = "memory-kept"
	MaxKept = 100
)

// TextsError is why an agent's memory files could not be written. Its text
// is fixed wording, safe to show.
type TextsError struct{ Why string }

func (e *TextsError) Error() string { return "the agent's memory files could not be written: " + e.Why }

// CheckTexts says what is wrong with texts as an agent's memory files, or
// "": at most MaxTexts, MaxTextBytes of text in all, each named by a
// relative path with forward slashes that ends in .md, holds no "..", "."
// or empty part and starts no part with a dot, at most 200 bytes. No two may
// need one place (place), nor may a file be another's folder.
func CheckTexts(texts map[string]string) string { return checkTexts(texts, MaxTexts, MaxTextBytes) }

func checkTexts(texts map[string]string, most, mostBytes int) string {
	if len(texts) > most {
		return "memory holds at most 20 files"
	}
	total := 0
	for p, t := range texts {
		if why := textPathWhy(p); why != "" {
			return why
		}
		if !utf8.ValidString(t) || strings.ContainsRune(t, 0) {
			return "each memory file must be text"
		}
		total += len(t)
	}
	if total > mostBytes {
		return "memory files hold at most 65536 bytes (64 KiB) of text in all"
	}
	files := map[string]bool{}
	for p := range texts {
		if files[place(p)] {
			return "two memory files have one path, but for the case of its letters or how their accents are stored"
		}
		files[place(p)] = true
	}
	for p := range files {
		for d := path.Dir(p); d != "."; d = path.Dir(d) {
			if files[d] {
				return "a memory file's path is the folder of another's"
			}
		}
	}
	return ""
}

// place is p as a Mac's disk tells files apart: paths that differ only in the
// case of their letters, or in an accent kept in its letter or beside it, are one.
func place(p string) string { return norm.NFC.String(strings.ToLower(norm.NFD.String(p))) }

// textPathWhy says what is wrong with p as a memory file's path, or "".
func textPathWhy(p string) string {
	const shape = "a memory file's path is relative, ends in .md, and has no part that is empty, starts with a dot or is .., such as CLAUDE.md or memory/notes.md"
	if p == "" || len(p) > 200 || !utf8.ValidString(p) || !strings.HasSuffix(p, ".md") || strings.ContainsAny(p, "\\\x00\r\n") {
		return shape
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || strings.HasPrefix(part, ".") {
			return shape
		}
	}
	if path.Clean(p) != p {
		return shape
	}
	return ""
}

// Placed is what WriteTexts did in a home: the texts it wrote, relative to the
// config folder, and where it put what it kept, relative to the home.
type Placed struct{ Written, Kept []string }

// WriteTexts makes the memory files under dir (the tool's config folder,
// relative to home) what texts say, and writes record, the runner's record of
// them, outside the home. Run at the start of each turn, with the agent's home
// lock held. A turn of the agent may run meanwhile, and reads the earlier text
// or the new one, whole.
//
// A text's file is written when the home does not hold it as the runner wrote
// it. What was there, a link or a folder too, or a link or file where a folder
// on its way belongs, is moved to KeptDir, unless it is the runner's own file,
// unchanged. A file the runner wrote that texts no longer name leaves the
// config folder by the same rule. A file it has no record of is not looked at.
// Files under another tool's config folder are left to that tool's turns.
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
func WriteTexts(home, dir, record string, texts map[string]string, remove func(r *os.Root, name string) error) (Placed, error) {
	if why := checkTexts(texts, maxWritten, maxWrittenBytes); why != "" {
		return Placed{}, &TextsError{Why: why}
	}
	dir = filepath.Clean(dir)
	if dir == "." || filepath.IsAbs(dir) || !underHome(dir) {
		return Placed{}, &TextsError{Why: "the tool keeps no config folder in the agent's home"}
	}
	b, err := readRecord(record)
	if err != nil {
		return Placed{}, &TextsError{Why: "the record of the files written earlier could not be read"}
	}
	root, err := os.OpenRoot(home)
	if err == nil {
		defer root.Close()
		err = root.MkdirAll(dir, 0o700)
	}
	if err != nil {
		return Placed{}, &TextsError{Why: "the tool's config folder in the agent's home could not be opened"}
	}
	w := &textWriter{root: root, dir: dir, ours: parseTextRecord(b), want: map[string]string{}}
	for p, text := range texts {
		w.want[filepath.Join(dir, p)] = hashOf([]byte(text))
	}
	// The record names what is about to be written before any file changes, beside
	// what was there, so whatever stops this start, a file of the runner's is known
	// as its own.
	first := maps.Clone(w.ours)
	for name, h := range w.want {
		if !w.isOurs(name, h) {
			first[name] = append(slices.Clone(first[name]), h)
		}
	}
	if next := formatTextRecord(first); !bytes.Equal(next, b) {
		if err := saveRecord(record, next); err != nil {
			return Placed{}, &TextsError{Why: "the record of the files written could not be kept"}
		}
		b = next
	}
	why := w.all(texts)
	if now := formatTextRecord(w.ours); !bytes.Equal(now, b) {
		if err := saveRecord(record, now); err != nil && why == "" {
			why = "the record of the files written could not be kept"
		}
	}
	w.tidy(remove)
	if why != "" {
		return w.did, &TextsError{Why: why}
	}
	return w.did, nil
}

// textWriter is one WriteTexts. Every path in it is relative to the home.
type textWriter struct {
	root *os.Root
	dir  string
	ours map[string][]string // each file the runner wrote, to the hashes of the texts it may hold
	want map[string]string   // each file control has now, to its text's hash
	did  Placed
}

// isOurs says the runner wrote a text of hash h at name.
func (w *textWriter) isOurs(name, h string) bool { return slices.Contains(w.ours[name], h) }

// all takes away what control no longer has, then writes what it has. It
// answers why it stopped, or "".
func (w *textWriter) all(texts map[string]string) string {
	for _, name := range slices.Sorted(maps.Keys(w.ours)) {
		if _, ok := w.want[name]; ok || !strings.HasPrefix(name, w.dir+string(filepath.Separator)) {
			continue
		}
		if at, err := w.blocked(name); err != nil {
			return "a memory file control no longer has could not be looked at"
		} else if at == "" {
			if err := w.take(name); err != nil {
				return "a memory file control no longer has could not be moved to " + KeptDir
			}
		}
		delete(w.ours, name)
	}
	for _, p := range slices.Sorted(maps.Keys(texts)) {
		wrote, err := w.put(filepath.Join(w.dir, p), texts[p])
		if err != nil {
			return "a memory file could not be written, or what was at its place could not be moved to " + KeptDir
		}
		if wrote {
			w.did.Written = append(w.did.Written, p)
		}
	}
	return ""
}

// put makes text the file at name, and says whether it had to. The text is
// written whole in a slot first. Nothing at name: it is linked there, which
// fails when something has come there meanwhile. Something: the two change
// places in one step, so a turn that reads name finds one or the other, and
// the slot holds what was there. A disk that cannot do that has it moved first.
func (w *textWriter) put(name, text string) (bool, error) {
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
	if w.isOurs(name, w.want[name]) && w.hash(name) == w.want[name] {
		w.ours[name] = []string{w.want[name]}
		return false, nil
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
	_, err = f.WriteString(text)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	// More than one try is for a disk with no swap, where a turn may fill the
	// place again once it is emptied. Each of those is kept, so MaxKept ends it.
	for try := 0; err == nil && try < MaxKept; try++ {
		err = w.root.Link(slot, name)
		if err == nil {
			w.drop(slot)
			w.ours[name] = []string{w.want[name]}
			return true, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			break
		}
		w.openUp(name)
		if exchange(w.root, slot, name) == nil {
			w.settle(slot, name)
			w.ours[name] = []string{w.want[name]}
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
func (w *textWriter) take(name string) error {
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

// settle decides on what slot holds, which was at name: the runner's own text,
// as it wrote it or as control has it, goes, and anything else is kept.
func (w *textWriter) settle(slot, name string) {
	if h := w.hash(slot); h != "" && (h == w.want[name] || w.isOurs(name, h)) {
		w.drop(slot)
		return
	}
	w.did.Kept = append(w.did.Kept, filepath.ToSlash(slot))
}

// slot is a free place in KeptDir for what is at name, its folders made.
func (w *textWriter) slot(name string) (string, error) {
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
func (w *textWriter) slots() (nums []int, err error) {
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
func (w *textWriter) drop(slot string) {
	for p := slot; p != KeptDir && p != "."; p = filepath.Dir(p) {
		_ = w.root.Remove(p)
	}
}

// tidy removes the oldest of what is kept past MaxKept, when this start kept
// something, and KeptDir when it is empty. What cannot be removed waits for
// the next time.
func (w *textWriter) tidy(remove func(r *os.Root, name string) error) {
	if fi, err := w.root.Lstat(KeptDir); err != nil || !fi.IsDir() {
		return
	}
	if len(w.did.Kept) == 0 {
		_ = w.root.Remove(KeptDir)
		return
	}
	nums, err := w.slots()
	if err != nil || len(nums) <= MaxKept {
		return
	}
	kept, err := w.root.OpenRoot(KeptDir)
	if err != nil {
		return
	}
	defer kept.Close()
	for _, n := range nums[:len(nums)-MaxKept] {
		_ = remove(kept, strconv.Itoa(n))
	}
}

// blocked is the first link or file where a folder on the way from the config
// folder to name belongs, or "". Each folder there, the config folder first, is
// opened up (openUp) before anything in it is looked at.
func (w *textWriter) blocked(name string) (string, error) {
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
func (w *textWriter) openUp(name string) {
	if fi, err := w.root.Lstat(name); err == nil && fi.IsDir() && fi.Mode().Perm()&0o700 != 0o700 {
		_ = w.root.Chmod(name, 0o700)
	}
}

// hash is the hash of the file at name, or "" for anything that is no memory
// file the runner could have written: a link, a folder, one too big or one it
// cannot read.
func (w *textWriter) hash(name string) string {
	if fi, err := w.root.Lstat(name); err != nil || !fi.Mode().IsRegular() || fi.Size() > maxWrittenBytes {
		return ""
	}
	f, err := w.root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return ""
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxWrittenBytes+1))
	if err != nil || len(b) > maxWrittenBytes {
		return ""
	}
	return hashOf(b)
}

func hashOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// saveRecord is writeRecord; a test puts one that cannot in its place.
var saveRecord = writeRecord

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

// parseTextRecord reads the record: a line for each file the runner wrote, its
// text's hash, a space and its path from the home. A start that did not end well
// leaves a file two lines: the text it held, and the one it was to get. Any other line proves
// nothing of a file, and is left out.
func parseTextRecord(b []byte) map[string][]string {
	out := map[string][]string{}
	for line := range strings.Lines(string(b)) {
		h, name, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		if raw, err := hex.DecodeString(h); err != nil || len(raw) != sha256.Size || !underHome(name) || filepath.Clean(name) != name {
			continue
		}
		out[name] = append(out[name], h)
	}
	return out
}

func formatTextRecord(ours map[string][]string) []byte {
	var b bytes.Buffer
	for _, name := range slices.Sorted(maps.Keys(ours)) {
		for _, h := range ours[name] {
			b.WriteString(h + " " + name + "\n")
		}
	}
	return b.Bytes()
}
