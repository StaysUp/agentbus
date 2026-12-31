package homefiles

// An agent's memory files: texts the agent's own fields give (agents'
// memory), written into its home on a runner, under its tool's config
// folder. The runner gives each file once. From then on it is the agent's:
// the runner never overwrites it, never writes it again and never removes it.
// So nothing it does can meet an edit of a turn that runs at the same time. A
// record outside the home, one path per line, names the files given.

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"
)

// MaxTexts bounds an agent's memory files in number, and MaxTextBytes
// their text in all, in bytes.
const (
	MaxTexts     = 20
	MaxTextBytes = 64 << 10
)

// TextsError is why an agent's memory files could not be written. Its text
// is fixed wording, safe to show.
type TextsError struct{ Why string }

func (e *TextsError) Error() string { return "the agent's memory files could not be written: " + e.Why }

// CheckTexts says what is wrong with texts as an agent's memory files, or
// "": at most MaxTexts, MaxTextBytes of text in all, each named by a
// relative path with forward slashes that ends in .md, holds no "..", "."
// or empty part and starts no part with a dot, at most 200 bytes.
func CheckTexts(texts map[string]string) string {
	if len(texts) > MaxTexts {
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
	if total > MaxTextBytes {
		return "memory files hold at most 65536 bytes (64 KiB) of text in all"
	}
	return ""
}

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

// WriteTexts gives texts, each at its path under dir (the tool's config
// folder, relative to home), to the home, and adds them to record, the
// runner's record of what it gave there, outside the home. Run at the start
// of each turn, with the agent's home lock held.
//
// A text whose path the record names is never looked at again, whatever
// became of the file and whatever the text is now. The record names a file by
// its path from the home, so a change of the agent's tool, whose config
// folder is another, gives the files there anew. Where something is at a
// text's place already, or a link or file is where a folder on its way would
// be, that is the agent's: it stays, and the text counts as given.
//
// Every step goes through an os.Root at the config folder, so a link there
// never leads out of it. written are the paths written this time, relative to
// dir and sorted.
func WriteTexts(home, dir, record string, texts map[string]string) (written []string, err error) {
	if why := CheckTexts(texts); why != "" {
		return nil, &TextsError{Why: why}
	}
	if dir == "" || filepath.IsAbs(dir) || !underHome(filepath.Clean(dir)) {
		return nil, &TextsError{Why: "the tool keeps no config folder in the agent's home"}
	}
	dir = filepath.Clean(dir)
	b, err := readRecord(record)
	if err != nil {
		return nil, &TextsError{Why: "the record of the files written earlier could not be read"}
	}
	given, ok := parseTextRecord(b)
	if !ok {
		return nil, &TextsError{Why: "the record of the files written earlier is not one this runner wrote"}
	}
	name := func(p string) string { return filepath.ToSlash(dir) + "/" + p }
	todo := slices.DeleteFunc(slices.Sorted(maps.Keys(texts)), func(p string) bool { return given[name(p)] })
	if len(todo) == 0 {
		return nil, nil
	}
	root, err := configRoot(home, dir)
	if err != nil {
		return nil, &TextsError{Why: "the tool's config folder in the agent's home could not be opened"}
	}
	defer root.Close()
	for _, p := range todo {
		ok, err := writeNew(root, filepath.FromSlash(p), texts[p])
		if err != nil {
			return nil, &TextsError{Why: "a memory file could not be written"}
		}
		if ok {
			written = append(written, p)
		}
		given[name(p)] = true
	}
	if err := writeRecord(record, formatTextRecord(given)); err != nil {
		return nil, &TextsError{Why: "the record of the files written could not be kept"}
	}
	return written, nil
}

// configRoot opens dir in home, made when it is missing, as a root of its
// own. A link there may lead elsewhere in the home, never out of it.
func configRoot(home, dir string) (*os.Root, error) {
	h, err := os.OpenRoot(home)
	if err != nil {
		return nil, err
	}
	defer h.Close()
	if err := h.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return h.OpenRoot(dir)
}

// writeNew writes text at rel in root when nothing is there, whole or not at
// all: to a file of a random name beside it, then linked into place, which
// fails when a file has come there meanwhile. False, with no error, when the
// place, or a folder on its way, is taken.
func writeNew(root *os.Root, rel, text string) (bool, error) {
	parent := filepath.Dir(rel)
	for at := ""; parent != "."; {
		rest := strings.TrimPrefix(strings.TrimPrefix(parent, at), string(filepath.Separator))
		if rest == "" {
			break
		}
		part, _, _ := strings.Cut(rest, string(filepath.Separator))
		at = filepath.Join(at, part)
		fi, err := root.Lstat(at)
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			return false, err
		}
		if !fi.IsDir() {
			return false, nil
		}
	}
	if _, err := root.Lstat(rel); err == nil {
		return false, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if err := root.MkdirAll(parent, 0o700); err != nil {
		return false, err
	}
	tmp := filepath.Join(parent, ".agentbus-"+rand.Text())
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return false, err
	}
	defer func() { _ = root.Remove(tmp) }()
	_, err = f.WriteString(text)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return false, err
	}
	if err := root.Link(tmp, rel); errors.Is(err, fs.ErrExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return true, nil
}

// parseTextRecord reads a record of given texts: one path per line, from the
// home, ending in .md. ok is false for anything else.
func parseTextRecord(b []byte) (map[string]bool, bool) {
	out := map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		p := sc.Text()
		if !strings.HasSuffix(p, ".md") || !underHome(filepath.Clean(filepath.FromSlash(p))) {
			return nil, false
		}
		out[p] = true
	}
	return out, sc.Err() == nil
}

func formatTextRecord(given map[string]bool) []byte {
	var b bytes.Buffer
	for _, p := range slices.Sorted(maps.Keys(given)) {
		b.WriteString(p + "\n")
	}
	return b.Bytes()
}
