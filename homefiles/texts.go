package homefiles

// An agent's memory files: texts the agent's own fields give (agents'
// memory), written into its home on a runner, under its tool's config
// folder. The runner writes each once, and again only while the home's
// file still holds what it wrote: a file the agent has changed, and any
// file it did not write, is the agent's and is never overwritten or
// removed. A record outside the home, one line per file it wrote, holds the
// sha256 of what it wrote.

import (
	"bufio"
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

// WriteTexts writes texts, each at its path under dir (the tool's config
// folder, relative to home), into home, and keeps record, the runner's
// record of what it wrote there, outside the home. Run at the start of each
// turn, with the agent's home lock held.
//
// A text is written when nothing is at its place and the record lists no
// file there, or when the home's file still holds exactly what the runner
// last wrote (its sha256 in the record) and the text has changed. A file
// the record lists that the agent changed or removed leaves the record: the runner
// never writes it again. A file the runner did not write, a folder or a
// link at a text's place, stays as it is. A text no longer given is removed
// only while the home's file holds what the runner wrote. It never removes
// a folder, and every step in the home goes through an os.Root at it, so a
// link there never leads out.
//
// A file the runner wrote that the agent removed stays removed.
//
// written are the paths it wrote this time, kept those it left as the agent
// has them (changed, removed, or never the runner's), both relative to dir
// and sorted.
func WriteTexts(home, dir, record string, texts map[string]string) (written, kept []string, err error) {
	if why := CheckTexts(texts); why != "" {
		return nil, nil, &TextsError{Why: why}
	}
	if dir == "" || filepath.IsAbs(dir) || !underHome(filepath.Clean(dir)) {
		return nil, nil, &TextsError{Why: "the tool keeps no config folder in the agent's home"}
	}
	b, err := readRecord(record)
	if err != nil {
		return nil, nil, &TextsError{Why: "the record of the files written earlier could not be read"}
	}
	was, ok := parseTextRecord(b)
	if !ok {
		return nil, nil, &TextsError{Why: "the record of the files written earlier is not one this runner wrote"}
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return nil, nil, &TextsError{Why: "the agent's home could not be opened"}
	}
	defer root.Close()
	now := map[string]string{}
	for _, p := range slices.Sorted(maps.Keys(texts)) {
		at := filepath.Join(dir, filepath.FromSlash(p))
		want := sum([]byte(texts[p]))
		have, state := fileSum(root, at)
		prior, listed := was[p]
		switch {
		case state == missing && !listed:
			// Nothing there, and never written: written now.
		case state == regular && listed && have == prior:
			if have == want {
				now[p] = prior
				continue
			}
		default:
			kept = append(kept, p)
			continue
		}
		if err := writeText(root, at, texts[p]); err != nil {
			return nil, nil, &TextsError{Why: "a memory file could not be written"}
		}
		now[p] = want
		written = append(written, p)
	}
	for _, p := range slices.Sorted(maps.Keys(was)) {
		if _, given := texts[p]; given {
			continue
		}
		at := filepath.Join(dir, filepath.FromSlash(p))
		if have, state := fileSum(root, at); state == regular && have == was[p] {
			if err := root.Remove(at); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, nil, &TextsError{Why: "a memory file no longer given could not be removed"}
			}
		}
	}
	if err := writeRecord(record, formatTextRecord(now)); err != nil {
		return nil, nil, &TextsError{Why: "the record of the files written could not be kept"}
	}
	return written, kept, nil
}

// File states at a text's place.
const (
	missing = iota
	regular
	other // a folder, a link, a pipe: never the runner's
)

// fileSum is the sha256 of the regular file at rel in root, read without
// following a link or waiting on a pipe, and what is there.
func fileSum(root *os.Root, rel string) (string, int) {
	fi, err := root.Lstat(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return "", missing
	}
	if err != nil || !fi.Mode().IsRegular() {
		return "", other
	}
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", other
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return "", other
	}
	h := sha256.New()
	// Bigger than any text it could have written: it differs, so it is kept.
	if _, err := io.Copy(h, io.LimitReader(f, MaxTextBytes+1)); err != nil {
		return "", other
	}
	return hex.EncodeToString(h.Sum(nil)), regular
}

// writeText writes text at rel in root, whole: to a new file beside it,
// renamed over its place, which is missing or a file the runner wrote.
func writeText(root *os.Root, rel, text string) error {
	if err := root.MkdirAll(filepath.Dir(rel), 0o700); err != nil {
		return err
	}
	tmp := rel + ".agentbus-new"
	if err := root.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = root.Rename(tmp, rel)
	}
	if err != nil {
		_ = root.Remove(tmp)
	}
	return err
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// parseTextRecord reads a record of written texts: one line per file, its
// sha256 in hex, a tab, its path. ok is false for anything else.
func parseTextRecord(b []byte) (map[string]string, bool) {
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		h, p, found := strings.Cut(sc.Text(), "\t")
		if !found || len(h) != 64 || strings.Trim(h, "0123456789abcdef") != "" || textPathWhy(p) != "" {
			return nil, false
		}
		out[p] = h
	}
	return out, sc.Err() == nil
}

func formatTextRecord(m map[string]string) []byte {
	var b bytes.Buffer
	for _, p := range slices.Sorted(maps.Keys(m)) {
		b.WriteString(m[p] + "\t" + p + "\n")
	}
	return b.Bytes()
}
