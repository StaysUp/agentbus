package credentials

// Control's subscriptions folder: the API keys set in Settings (keys.go), and
// the token files a Connect kept there before 0.6.11.
//
// Since 0.6.11 a plan turn uses its tool's own login on the machine that runs
// it, and control holds no personal login. A token file a Connect kept is
// never opened again: not for a turn, not to renew it, not to list models.
// AgentBus never removes it on its own (keep data): it stays on disk until
// the person removes it (RemoveStoredToken, from Remove on the Keys tab), and the
// list shows only that it is there and when it was last written (Left), read
// from the folder, never from the file.

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/staysup/agentbus/redact"
)

// Subscriptions is the folder that holds them.
type Subscriptions struct {
	Dir string
	Now func() time.Time // nil: time.Now

	mu sync.Mutex // one write of a file of the folder at a time
}

// Left is a token file a Connect kept before 0.6.11, as the list shows it:
// never its contents.
type Left struct {
	Harness string `json:"harness" doc:"The harness whose token it is, such as claude."`
	// At is the file's own time, read from the folder.
	At time.Time `json:"at" doc:"When the file was last written: its connect, or its last renewal before 0.6.11."`
}

// harnessShape is a harness name as a file name.
var harnessShape = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

func (s *Subscriptions) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// file is harness's token file. Its name holds no second dot, so it is never
// a key's file (KeyFile).
func (s *Subscriptions) file(harness string) (string, error) {
	if !harnessShape.MatchString(harness) {
		return "", errors.New("credentials: not a harness name")
	}
	return filepath.Join(s.Dir, harness+".json"), nil
}

// known is the one way a key the store keeps becomes a known value of this
// process, never forgotten (redact.Known): every key it writes or reads, so
// whatever uses one has it known first.
func known(vals ...string) { redact.Known.Pin(vals...) }

// writeFile writes b to p, a file of the folder, whole or not at all: a
// temporary file, readable by its owner only, renamed over p.
func (s *Subscriptions) writeFile(p string, b []byte) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return errors.New("credentials: the subscriptions folder could not be made")
	}
	f, err := os.CreateTemp(s.Dir, ".tmp-*")
	if err != nil {
		return errors.New("credentials: the file could not be kept")
	}
	tmp := f.Name()
	_, werr := f.Write(b)
	cerr := f.Close()
	if werr != nil || cerr != nil || os.Rename(tmp, p) != nil {
		_ = os.Remove(tmp)
		return errors.New("credentials: the file could not be kept")
	}
	return nil
}

// Left is harness's token file, if a Connect before 0.6.11 left one, or the
// home a Connect kept beside it (leftover, a folder name such as agy-home;
// empty: none), with the later of their times. Only the folder is read
// (Lstat): no file is opened.
func (s *Subscriptions) Left(harness, leftover string) (Left, bool) {
	paths, err := s.leftPaths(harness, leftover)
	if err != nil {
		return Left{}, false
	}
	var l Left
	found := false
	for i, p := range paths {
		fi, err := os.Lstat(p)
		// The token is a file; a kept home is a folder.
		if err != nil || (i == 0 && !fi.Mode().IsRegular()) || (i == 1 && !fi.IsDir()) {
			continue
		}
		if t := fi.ModTime().UTC(); !found || t.After(l.At) {
			l = Left{Harness: harness, At: t}
		}
		found = true
	}
	return l, found
}

// leftPaths are harness's token file and, when leftover is set, the home a
// Connect kept beside it.
func (s *Subscriptions) leftPaths(harness, leftover string) ([]string, error) {
	p, err := s.file(harness)
	if err != nil {
		return nil, err
	}
	out := []string{p}
	if leftover != "" {
		if !harnessShape.MatchString(leftover) {
			return nil, errors.New("credentials: not a folder name")
		}
		out = append(out, filepath.Join(s.Dir, leftover))
	}
	return out, nil
}

// RemoveStoredToken removes what a Connect before 0.6.11 left for harness: its token
// file and the home kept beside it (leftover). Only the person does this,
// with Remove on the Keys tab (DELETE /api/v0/subscriptions/{id}); nothing
// calls it on its own. A link is removed as a link: nothing it points to is
// touched. Nothing left is not an error.
func (s *Subscriptions) RemoveStoredToken(harness, leftover string) error {
	paths, err := s.leftPaths(harness, leftover)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	fail := errors.New("credentials: the stored token could not be removed")
	// The token is one file (or a link): a folder in its place is not a
	// token, and is left as it is, empty or not.
	if fi, err := os.Lstat(paths[0]); err == nil && !fi.IsDir() {
		if err := os.Remove(paths[0]); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fail
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fail
	}
	if len(paths) == 2 {
		// RemoveAll removes a link itself, and never follows one inside.
		if err := os.RemoveAll(paths[1]); err != nil {
			return fail
		}
	}
	return nil
}
