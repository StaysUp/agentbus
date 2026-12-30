package runner

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/staysup/agentbus/queue"
)

// diskWatch stands in for the disk's flushes while one of the runner's state
// files is written, and holds the order #805 needs: the file never has its
// name before its bytes are flushed, and its folder's names are flushed after
// it has it.
type diskWatch struct {
	t       *testing.T
	path    string
	fail    bool            // every flush fails
	flushed map[string]bool // the bytes of each file flushed
	// named: the folder was flushed holding path with flushed bytes, and then
	// its parent.
	named, parentNamed bool
}

func (w *diskWatch) sync(f *os.File) error {
	w.t.Helper()
	b, there := w.bytes()
	if there && !w.flushed[string(b)] {
		w.t.Errorf("%s is named with %q before its bytes were flushed", filepath.Base(w.path), b)
	}
	if w.fail {
		return errors.New("the disk is away")
	}
	switch info, err := f.Stat(); {
	case err != nil:
		w.t.Fatal(err)
	case !info.IsDir():
		fb, err := os.ReadFile(f.Name())
		if err != nil {
			w.t.Fatal(err)
		}
		w.flushed[string(fb)] = true
	case f.Name() == filepath.Dir(w.path):
		w.named = there && w.flushed[string(b)]
	case f.Name() == filepath.Dir(filepath.Dir(w.path)):
		w.parentNamed = w.named
	}
	return nil
}

func (w *diskWatch) bytes() ([]byte, bool) {
	b, err := os.ReadFile(w.path)
	return b, err == nil
}

// Each of the runner's state files is on the disk, its name too, once its
// writer says it is kept; and with a disk that cannot flush, none takes its
// name and its writer says it was not kept (#805: after a power cut, kept ends
// and outbox entries were empty files, which the next runner skipped).
func TestTheRunnersStateIsOnTheDiskWhenKept(t *testing.T) {
	for _, c := range []struct {
		name string
		// rig makes a writer that flushes through d, and says where it writes;
		// write says whether it kept the file.
		rig func(t *testing.T, d durable) (path string, write func() bool)
	}{
		{"a kept end", func(t *testing.T, d durable) (string, func() bool) {
			w := newOutboxWorld(t)
			w.finishes = filepath.Join(w.finishes, "finishes") // made by keep
			r := w.runner(t, http.NotFoundHandler(), nil)
			r.durable = d
			at := ownAttempt(r)
			return r.keptPath(at.a.ID), func() bool {
				var logged bool
				r.cfg.Logf = func(string, ...any) { logged = true }
				r.keep(at, queue.Finish{Status: queue.Finished, Session: "s1", Result: []byte(`{"state":"finished"}`)})
				return !logged
			}
		}},
		{"an outbox entry", func(t *testing.T, d durable) (string, func() bool) {
			w := newOutboxWorld(t)
			w.outbox = filepath.Join(w.outbox, "outbox") // made by saveOutbox
			r := w.runner(t, http.NotFoundHandler(), nil)
			r.durable = d
			at := ownAttempt(r)
			return r.outboxPath(at.a.ID), func() bool { return r.openOutbox(at) == "" }
		}},
		{"the runner's state", func(t *testing.T, d durable) (string, func() bool) {
			p := filepath.Join(t.TempDir(), "runner.json")
			return p, func() bool { return saveState(d, p, state{"r_1", "tok", 50, 2000}) == nil }
		}},
		{"the runner's identity", func(t *testing.T, d durable) (string, func() bool) {
			p := filepath.Join(t.TempDir(), "runner.json")
			return p, func() bool { return saveIdentity(d, p, queue.Runner{ID: "r_1"}, "tok", 50, 2000) == nil }
		}},
	} {
		for _, fail := range []bool{false, true} {
			w := &diskWatch{t: t, fail: fail, flushed: map[string]bool{}}
			var write func() bool
			w.path, write = c.rig(t, durable{sync: w.sync})
			kept := write()
			_, there := w.bytes()
			switch {
			case fail && (kept || there):
				t.Errorf("%s: with no flush, kept %v and named %v", c.name, kept, there)
			case !fail && !(kept && w.named && w.parentNamed):
				t.Errorf("%s: kept %v, its name flushed %v, its folder's name %v", c.name, kept, w.named, w.parentNamed)
			}
		}
	}
}

// The folder above may be one this user may not read, as /home on a shared server:
// the runner's identity is saved all the same.
func TestANameIsKeptBelowAFolderNobodyMayRead(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads every folder")
	}
	above := filepath.Join(t.TempDir(), "home")
	dir := filepath.Join(above, "me")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(above, 0o311); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(above, 0o700) })
	if err := (durable{}).named(dir); err != nil {
		t.Errorf("below it: %v", err)
	}
	if err := (durable{}).named(above); err == nil {
		t.Error("the folder itself, unread, was taken as flushed")
	}
}
