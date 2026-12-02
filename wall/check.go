package wall

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// ErrUnprotected is why a wall is not started: under the settings it was
// about to hand srt, a protected path could be written. Fixed wording.
var ErrUnprotected = errors.New("wall: under its settings a protected folder could be written, so the wall was not started")

// Check is the one check of a wall's final settings, before srt starts,
// whatever built them (found in review 2026-11-28: three rounds of findings
// in how the write list was built). It reads the settings from the very
// bytes srt is handed, accepts only the exact shape the builder makes
// (exact, in shape.go), and refuses unless no protected path is writable
// under them, by its real path. The two kinds of protected folder are told
// apart (found in review 2026-11-29, t_e8a630f24993fbbf: one list let a
// registered project be carved like a folder of AgentBus's):
//
//   - whole, the person's registered folders and the wall's own files: a
//     deny covers each, whole. Never carved: a folder the turn writes inside
//     one does not open it.
//
//   - ours, AgentBus's own folders a turn works in (the copies folder):
//     a deny covers it, or a folder the turn writes (turn) lies strictly
//     inside it, and then everything in it on disk but the turn's own
//     folders is not writable, the same way, down the tree. A new entry made
//     later in such a folder is the documented limit (README). One that is,
//     or is inside, a folder the turn writes is writable whole, and refused.
//
//   - The tree is walked without following links, and a folder that cannot
//     be listed refuses.
//
//   - A folder the turn writes whose real path is in a folder of ours must
//     be spelled there, reached through folders, not links: a link would
//     make a protected folder look like the turn's own.
//
//   - srt's own programs (Tools, Linux) are outside the copy and every
//     folder of AgentBus's, by their real paths: srt runs them before the
//     wall is there, so one the turn could have written would run with no
//     wall (found in review 2026-11-29, t_d30bb016c76d34ec).
//
//   - Reads the same way, around the turn's folders and read (found
//     2026-11-30: the owner's token was readable from a Copy turn).
//
//   - data, AgentBus's data folder, is denied and hidden whole, so what is
//     made in it later is covered too (found in review 2026-11-30).
//
// turn are the turn's copy, first, and the folders it keeps; read are the
// folders in ours it reads but never writes (Spec.Read).
func Check(settings []byte, whole, ours []string, data string, turn, read []string) error {
	// The settings are the exact shape the builder makes, and nothing else
	// (exact): allowWrite is "/", so denyWrite alone tells what is writable,
	// and allowRead is empty, so denyRead alone tells what is readable.
	denied, hidden, _, tools, err := exact(settings)
	if err != nil {
		return err
	}
	outside := append([]string{}, ours...)
	if data != "" {
		outside = append(outside, data)
	}
	if len(turn) > 0 {
		outside = append(outside, turn[0])
	}
	for _, t := range tools {
		rt := resolved(t)
		for _, o := range outside {
			if under(rt, []string{resolved(o)}) {
				return ErrUnprotected
			}
		}
	}
	for _, p := range append(append([]string{}, whole...), ours...) {
		if err := plain(resolved(p)); err != nil {
			return err
		}
	}
	writable := func(p string) bool { return !under(p, denied) }
	readable := func(p string) bool { return !under(p, hidden) }
	for _, p := range whole {
		if writable(resolved(p)) {
			return ErrUnprotected
		}
	}
	if data != "" {
		rd := resolved(data)
		if err := plain(rd); err != nil {
			return err
		}
		if writable(rd) || readable(rd) {
			return ErrUnprotected
		}
	}
	ownReal, err := spelled(turn, ours)
	if err != nil {
		return err
	}
	readReal, err := spelled(read, ours)
	if err != nil {
		return err
	}
	if err := closed(ours, writable, ownReal); err != nil {
		return err
	}
	return closed(ours, readable, append(ownReal, readReal...))
}

// spelled is each of dirs by its real path, spelled in ours (Check).
func spelled(dirs, ours []string) ([]string, error) {
	var out []string
	for _, k := range dirs {
		r := resolved(k)
		for _, p := range ours {
			if r == resolved(p) || within(r, resolved(p)) {
				if !spelledIn(k, p, r) {
					return nil, ErrUnprotected
				}
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// closed is Check's walk of ours under open (writable, or readable), with
// kept the folders left open in it.
func closed(ours []string, open func(string) bool, kept []string) error {
	isKept := func(p string) bool {
		for _, k := range kept {
			if k == p {
				return true
			}
		}
		return false
	}
	holdsKept := func(p string) bool {
		for _, k := range kept {
			if within(k, p) {
				return true
			}
		}
		return false
	}
	var walk func(p string, top bool) error
	walk = func(p string, top bool) error {
		if !open(p) || (!top && isKept(p)) {
			return nil
		}
		fi, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) && !top {
			return nil // gone since it was listed
		}
		if err != nil || !fi.IsDir() || !holdsKept(p) {
			return ErrUnprotected
		}
		entries, err := os.ReadDir(p)
		if err != nil {
			return ErrUnprotected
		}
		for _, e := range entries {
			if err := walk(filepath.Join(p, e.Name()), false); err != nil {
				return err
			}
		}
		return nil
	}
	for _, p := range ours {
		rp := resolved(p)
		if _, err := os.Lstat(rp); errors.Is(err, os.ErrNotExist) {
			// Not there: only a deny keeps it from being made.
			if open(rp) {
				return ErrUnprotected
			}
			continue
		}
		if err := walk(rp, true); err != nil {
			return err
		}
	}
	return nil
}

// under says p is one of dirs or inside one, as srt matches a literal path.
func under(p string, dirs []string) bool {
	for _, d := range dirs {
		if p == d || within(p, d) {
			return true
		}
	}
	return false
}

// spelledIn says k, whose real path r is in the protected folder p, is
// spelled inside p and reached from it through folders only: r is p's real
// path joined with k's path in p, and no folder on the way is a link.
func spelledIn(k, p, r string) bool {
	k, root := abs(k), resolved(p)
	var rel string
	switch {
	case k == abs(p) || k == root:
		return r == root
	case within(k, abs(p)):
		rel = strings.TrimPrefix(k, strings.TrimSuffix(abs(p), "/")+"/")
	case within(k, root):
		rel = strings.TrimPrefix(k, strings.TrimSuffix(root, "/")+"/")
	default:
		return false
	}
	at := root
	for _, part := range strings.Split(rel, "/") {
		at = filepath.Join(at, part)
		fi, err := os.Lstat(at)
		if errors.Is(err, os.ErrNotExist) {
			return filepath.Join(root, rel) == r
		}
		if err != nil || !fi.IsDir() {
			return false
		}
	}
	return at == r
}
