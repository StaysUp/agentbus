package credentials

// Control's subscriptions folder: the API keys set in Settings (keys.go), and
// the token files a Connect kept there before 0.6.11.
//
// Since 0.6.11 a plan turn uses its tool's own login on the machine that runs
// it, and control holds no personal login. A token file a Connect kept is
// never opened again: not for a turn, not to renew it, not to list models.
// Nothing lists it, and nothing removes it (keep data, decided
// 2026-12-14): it stays on disk as it is.

import (
	"errors"
	"os"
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

func (s *Subscriptions) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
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
