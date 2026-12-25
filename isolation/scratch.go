package isolation

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// A session's scratch is a folder of its own under the runner's work folder,
// beside the copies, for a session with no working folder. It is no space: it
// has no source, no checkpoints and nothing to apply. It is made on first use
// and goes with the last open session that works in it.

// ErrNotScratch: what is at a scratch's name is not a folder this package made.
var ErrNotScratch = errors.New("isolation: the scratch folder's place holds something else")

// ScratchDir is where session's scratch is under dir, or "" for a name that is
// no id. It only names it.
func ScratchDir(dir, session string) string {
	if dir == "" || !spaceName.MatchString(session) {
		return ""
	}
	return filepath.Join(dir, session)
}

// MakeScratch makes session's scratch under dir when it is not there, private to
// the runner's user, and answers it. A link or a file in its place is refused,
// never followed.
func MakeScratch(dir, session string) (string, error) {
	p := ScratchDir(dir, session)
	if p == "" {
		return "", ErrNotScratch
	}
	for _, d := range []string{dir, p} {
		if err := os.Mkdir(d, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return "", err
		}
		if fi, err := os.Lstat(d); err != nil {
			return "", err
		} else if !fi.IsDir() {
			return "", ErrNotScratch
		}
	}
	return p, nil
}

// RemoveScratch removes session's scratch under dir with everything in it, and
// says whether one was there. A link in it goes as a link; what it points to
// stays.
func RemoveScratch(dir, session string) (there bool, err error) {
	p := ScratchDir(dir, session)
	if p == "" || !exists(p) {
		return false, nil
	}
	return true, removeAll(p)
}
