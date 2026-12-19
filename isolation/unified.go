package isolation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/staysup/agentbus/workspace"
)

// Limits of the per-file diffs a checkpoint diff carries.
const (
	// MaxFileDiff bounds one side of a file that gets a diff.
	MaxFileDiff = workspace.MaxFileDiff
	// MaxFileDiffs bounds every file's diff together: the 1 MiB of diffs a
	// turn's turn.changed holds.
	MaxFileDiffs = workspace.MaxFileDiffs
)

// diffsTime bounds every diff of one checkpoint diff together. Past it the
// files left are marked DiffLeftOut with DiffsCut, as past the byte budget:
// a git that hangs, or a great many slow files, never holds the space for
// long. A variable so a test can shorten it.
var diffsTime = 2 * time.Minute

// unified is git's unified diff of path from a to b (workspace.UnifiedCount).
func unified(ctx context.Context, path string, a, b []byte, change string) (string, error) {
	d, _, _, err := workspace.UnifiedCount(ctx, path, a, b, change)
	return d, err
}

// addFileDiffs gives each changed text file of c its own unified diff, from
// its content at a to its content at b. A file's content at either side is
// read by end: its saved copy, or the space's folder while the file there is
// still as it was then. Its earlier content may also be a blob of the
// snapshot the copy was built from, or, on the local fast path, the
// person's folder read through the Lender while the file there is still as
// it was at a (a clone's base saves nothing). A file with no diff that has a
// change of content is marked DiffLeftOut: binary, a link, too big, past the
// budget or diffsTime, or its earlier content is not kept. Each diff is
// git's own; with no git to run, no file gets one and DiffsWhy says so.
func addFileDiffs(s *Space, end func(rel string, f workspace.File, max int) ([]byte, bool), a, b *workspace.Snapshot, c *workspace.Changes) {
	read := func(rel string, f workspace.File) ([]byte, bool) {
		if f.Mode&fs.ModeSymlink != 0 || f.Size > MaxFileDiff {
			return nil, false
		}
		return end(rel, f, MaxFileDiff)
	}
	budget := MaxFileDiffs
	ctx, cancel := context.WithTimeout(context.Background(), diffsTime)
	defer cancel()
	for i := range c.Files {
		ch := &c.Files[i]
		var old, cur []byte
		ok := true
		if ch.Change != "added" {
			fa, _ := a.File(ch.Path)
			old, ok = read(ch.Path, fa)
			if !ok && fa.Mode&fs.ModeSymlink == 0 && fa.Size <= MaxFileDiff && fa.Hash != "" && baseContent(s, ch.Path, fa) {
				old, ok = read(ch.Path, fa)
			}
		}
		if ok && ch.Change != "deleted" {
			fb, _ := b.File(ch.Path)
			cur, ok = read(ch.Path, fb)
		}
		if ok && (!isText(old) || !isText(cur)) {
			ok = false
		}
		if !ok {
			ch.DiffLeftOut = true
			continue
		}
		if bytes.Equal(old, cur) {
			continue // only its mode changed
		}
		if ctx.Err() != nil {
			ch.DiffLeftOut, c.DiffsCut = true, true
			continue
		}
		d, err := unified(ctx, ch.Path, old, cur, ch.Change)
		if errors.Is(err, workspace.ErrNoGit) {
			ch.DiffLeftOut, c.DiffsWhy = true, workspace.DiffsNoGit
			continue
		}
		if err != nil {
			// A git that failed, or the time ran out: the later files are
			// cut too, by the check above.
			ch.DiffLeftOut, c.DiffsCut = true, c.DiffsCut || ctx.Err() != nil
			continue
		}
		if len(d) > budget {
			ch.DiffLeftOut, c.DiffsCut = true, true
			continue
		}
		budget -= len(d)
		ch.Diff = &d
	}
}

// readMatching reads rel of rt, at most max bytes, when its content still
// has hash.
func readMatching(rt *os.Root, rel, hash string, max int) ([]byte, bool) {
	body, ok := readRegular(rt, filepath.FromSlash(rel), max)
	if !ok {
		return nil, false
	}
	sum := sha256.Sum256(body)
	if hex.EncodeToString(sum[:]) != hash {
		return nil, false
	}
	return body, true
}

// isText: valid UTF-8 with no NUL byte.
func isText(b []byte) bool {
	return bytes.IndexByte(b, 0) < 0 && utf8.Valid(b)
}

// baseContent saves the earlier content of rel, f, among s's saved files,
// from the snapshot's blobs or the person's folder, and says whether it
// could.
func baseContent(s *Space, rel string, f workspace.File) bool {
	if fromBlobs(s, f.Hash) {
		return true
	}
	h, saved, ok := lend(context.Background(), s, rel, f, true)
	return ok && saved && h == f.Hash
}
