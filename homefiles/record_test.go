package homefiles

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/testwait"
)

// copyHome is one session's home, its record, and the home of the runner's user.
type copyHome struct{ user, home, record string }

func newCopyHome(t *testing.T) copyHome {
	return copyHome{t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "record")}
}

func (p copyHome) copy(grants ...string) error {
	return CopyGrants(p.home, p.record, p.user, grants, signIns)
}

// gone fails the test when rel is in the home.
func (p copyHome) gone(t *testing.T, rel string) {
	t.Helper()
	if b, err := os.ReadFile(filepath.Join(p.home, rel)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("~/%s is still there after its grant was taken away: %q, %v", rel, b, err)
	}
}

// own fails the test when the session's file at rel is not want.
func (p copyHome) own(t *testing.T, rel, want string) {
	t.Helper()
	if b, err := os.ReadFile(filepath.Join(p.home, rel)); string(b) != want {
		t.Errorf("~/%s, the session's own, is %q, %v; want %q", rel, b, err, want)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

const (
	ownServers     = `{"mcpServers":{"mine":{"command":"x"}},"state":1}`
	grantedServers = `{"mcpServers":{"granted":{"command":"y"}}}`
)

// A copy that stops part way keeps the record of what earlier turns copied, so a
// grant taken away later still takes its files back (#1083).
func TestCopyGrantsStoppedKeepsRecord(t *testing.T) {
	p := newCopyHome(t)
	write(t, filepath.Join(p.user, "cfg/token"), "synthetic-token")
	write(t, filepath.Join(p.user, ".claude.json"), grantedServers)
	must(t, p.copy("~/cfg", ClaudeJSON))
	// A new file needs a folder where the session has a file.
	write(t, filepath.Join(p.user, "cfg/a/new"), "x")
	write(t, filepath.Join(p.home, "cfg/a"), "the session's")
	if p.copy("~/cfg", ClaudeJSON) == nil {
		t.Fatal("the copy did not stop")
	}
	must(t, p.copy())
	p.gone(t, "cfg/token")
	p.own(t, "cfg/a", "the session's")
	for _, rel := range claudeJSONTo {
		p.own(t, rel, "{}")
	}
}

// A place left out for one call keeps its line in the record.
func TestCopyGrantsLeftOutKeepsRecord(t *testing.T) {
	p := newCopyHome(t)
	write(t, filepath.Join(p.user, ".claude.json"), grantedServers)
	must(t, p.copy(ClaudeJSON))
	must(t, CopyGrantsOutside(p.home, p.record, p.user, []string{ClaudeJSON}, signIns,
		func(rel string) bool { return rel == claudeJSONTo[1] }))
	must(t, p.copy())
	for _, rel := range claudeJSONTo {
		p.own(t, rel, "{}")
	}
}

// A removal that stops part way takes what is gone out of the record, so a file
// the session makes at its place later stays.
func TestCopyGrantsStoppedRemoval(t *testing.T) {
	p := newCopyHome(t)
	write(t, filepath.Join(p.user, "a"), "granted")
	write(t, filepath.Join(p.user, "b"), "granted")
	must(t, p.copy("~/a", "~/b"))
	b := filepath.Join(p.home, "b")
	must(t, os.Remove(b))
	write(t, filepath.Join(b, "x"), "a folder that is not empty cannot be removed")
	if p.copy() == nil {
		t.Fatal("the removal did not stop")
	}
	p.gone(t, "a")
	must(t, os.RemoveAll(b))
	write(t, filepath.Join(p.home, "a"), "the session's")
	must(t, p.copy())
	p.own(t, "a", "the session's")
}

// The session's own mcpServers stay when the granted ones never came: their merge
// failed, the session's file took none, or the granted file has none. A pipe at their place
// is an error, not a wait.
func TestCopyGrantsKeepsOwnServers(t *testing.T) {
	t.Run("merge failed", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root writes in a read-only folder")
		}
		p := newCopyHome(t)
		write(t, filepath.Join(p.user, ".claude.json"), grantedServers)
		write(t, filepath.Join(p.home, ".claude.json"), ownServers)
		must(t, os.Chmod(p.home, 0o500))
		err := p.copy(ClaudeJSON)
		must(t, os.Chmod(p.home, 0o700))
		if err == nil {
			t.Fatal("the merge did not fail")
		}
		must(t, p.copy())
		p.own(t, ".claude.json", ownServers)
	})
	t.Run("not merged", func(t *testing.T) {
		p := newCopyHome(t)
		write(t, filepath.Join(p.user, ".claude.json"), grantedServers)
		write(t, filepath.Join(p.home, ".claude.json"), "not JSON")
		must(t, p.copy(ClaudeJSON))
		write(t, filepath.Join(p.home, ".claude.json"), ownServers)
		must(t, p.copy())
		p.own(t, ".claude.json", ownServers)
	})
	t.Run("a pipe", func(t *testing.T) {
		p := newCopyHome(t)
		write(t, filepath.Join(p.user, ".claude.json"), grantedServers)
		must(t, p.copy(ClaudeJSON))
		at := filepath.Join(p.home, ".claude.json")
		must(t, os.Remove(at))
		if err := mkfifo(at); err != nil {
			t.Skip(err)
		}
		write(t, filepath.Join(p.user, ".claude.json"), "{}")
		done := make(chan error, 1)
		go func() { done <- p.copy(ClaudeJSON) }()
		if testwait.Recv(t, "CopyGrants to refuse a named pipe", done) == nil {
			t.Error("a pipe was taken for the session's file")
		}
	})
	t.Run("none granted", func(t *testing.T) {
		p := newCopyHome(t)
		write(t, filepath.Join(p.user, ".claude.json"), `{"state":2}`)
		write(t, filepath.Join(p.home, ".claude.json"), ownServers)
		must(t, p.copy(ClaudeJSON))
		p.own(t, ".claude.json", ownServers)
		must(t, p.copy())
		p.own(t, ".claude.json", ownServers)
	})
}

// A runner killed on the way leaves the record it wrote before the first copy.
// Here the last write of the record fails, which leaves that one too: a granted
// folder is at the name writeRecord writes to. The next call takes back each copy
// the killed one made, a replaced file too, and nothing it did not get to.
func TestCopyGrantsKilledKeepsRecord(t *testing.T) {
	p := newCopyHome(t)
	p.record = filepath.Join(p.home, "r")
	for _, rel := range []string{"cfg/token", "cfg/later", "cfg/with\ttab", "r.new/x", "was"} {
		write(t, filepath.Join(p.user, rel), "granted "+rel)
	}
	write(t, filepath.Join(p.user, ".claude.json"), grantedServers)
	// An older file of the session's, and one where a granted folder comes.
	write(t, filepath.Join(p.home, "was"), "the session's")
	age(t, filepath.Join(p.home, "was"), time.Hour)
	write(t, filepath.Join(p.user, "dir"), "a file first")
	must(t, p.copy("~/dir"))
	must(t, os.Remove(filepath.Join(p.user, "dir")))
	write(t, filepath.Join(p.user, "dir/token"), "granted")
	if p.copy("~/cfg", "~/r.new", "~/was", "~/dir", ClaudeJSON) == nil {
		t.Fatal("the last record was written")
	}
	p.own(t, "cfg/token", "granted cfg/token")
	b, err := os.ReadFile(p.record)
	must(t, err)
	var stages []string
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(filepath.Base(l), ".agentbus-tmp-") {
			stages = append(stages, l)
			write(t, filepath.Join(p.home, l), "gran")
		}
	}
	if len(stages) != 5 { // ~, .claude, cfg, dir and r.new
		t.Fatalf("the record does not name the file each copy is written to first: %q", b)
	}
	// As if killed before this one, and the session then made its own. Even one of
	// the same time is told by its size.
	later := filepath.Join(p.home, "cfg/later")
	fi, err := os.Stat(later)
	must(t, err)
	write(t, later, "the session's")
	must(t, os.Chtimes(later, fi.ModTime(), fi.ModTime()))
	must(t, p.copy())
	p.own(t, "cfg/later", "the session's")
	for _, rel := range append(stages, "cfg/token", "cfg/with\ttab", "r.new/x", "was", "dir/token") {
		p.gone(t, rel)
	}
	for _, rel := range claudeJSONTo {
		p.own(t, rel, "{}")
	}
}

// The file the servers were merged into has a later time than the session's had, so
// the next call can tell the two apart when they have one size.
func TestCopyGrantsMergedTime(t *testing.T) {
	p := newCopyHome(t)
	write(t, filepath.Join(p.user, ".claude.json"), grantedServers)
	age(t, filepath.Join(p.user, ".claude.json"), time.Hour)
	at := filepath.Join(p.home, ".claude.json")
	write(t, at, ownServers)
	was, err := os.Stat(at)
	must(t, err)
	must(t, p.copy(ClaudeJSON))
	if fi, err := os.Stat(at); err != nil || !fi.ModTime().After(was.ModTime()) {
		t.Errorf("the merged file's time is %v, %v; want it after %v", fi.ModTime(), err, was.ModTime())
	}
}

// A copy needs no write in the home's own folder, only in its file's.
func TestCopyGrantsReadOnlyHome(t *testing.T) {
	p := newCopyHome(t)
	write(t, filepath.Join(p.user, "cfg/token"), "granted")
	must(t, os.Mkdir(filepath.Join(p.home, "cfg"), 0o700))
	must(t, os.Chmod(p.home, 0o500))
	err := p.copy("~/cfg")
	must(t, os.Chmod(p.home, 0o700))
	must(t, err)
	p.own(t, "cfg/token", "granted")
}

// A copy the session removed is no longer the runner's, when a call stops before
// it comes again: the session's own at its place stays.
func TestCopyGrantsRemovedCopy(t *testing.T) {
	p := newCopyHome(t)
	write(t, filepath.Join(p.user, "a"), "granted")
	write(t, filepath.Join(p.user, "b"), "granted")
	write(t, filepath.Join(p.user, ".claude.json"), grantedServers)
	must(t, p.copy("~/a", "~/b", ClaudeJSON))
	for _, rel := range []string{"a", "b", ".claude.json"} {
		must(t, os.Remove(filepath.Join(p.home, rel)))
	}
	write(t, filepath.Join(p.home, "a/x"), "a folder that is not empty cannot be removed")
	if p.copy("~/b", ClaudeJSON) == nil {
		t.Fatal("the call did not stop")
	}
	must(t, os.RemoveAll(filepath.Join(p.home, "a")))
	write(t, filepath.Join(p.home, "b"), "the session's")
	write(t, filepath.Join(p.home, ".claude.json"), ownServers)
	must(t, p.copy())
	p.own(t, "b", "the session's")
	p.own(t, ".claude.json", ownServers)
	p.own(t, ".claude/.claude.json", "{}")
}

// What was in a folder is gone when the session has a file where the folder was:
// it stops no call, and the servers are taken out of the other file.
func TestCopyGrantsFolderGone(t *testing.T) {
	p := newCopyHome(t)
	write(t, filepath.Join(p.user, "cfg/token"), "granted")
	write(t, filepath.Join(p.user, ".claude.json"), grantedServers)
	must(t, p.copy("~/cfg", ClaudeJSON))
	for _, dir := range []string{"cfg", ".claude"} {
		must(t, os.RemoveAll(filepath.Join(p.home, dir)))
		write(t, filepath.Join(p.home, dir), "the session's")
	}
	must(t, p.copy())
	p.own(t, ".claude.json", "{}")
	p.own(t, "cfg", "the session's")
	p.own(t, ".claude", "the session's")
}

// The servers are taken out of one file when the other cannot be read, and out of
// that one once it can.
func TestCopyGrantsServersOneBlocked(t *testing.T) {
	p := newCopyHome(t)
	write(t, filepath.Join(p.user, ".claude.json"), grantedServers)
	must(t, p.copy(ClaudeJSON))
	nested := filepath.Join(p.home, ".claude/.claude.json")
	must(t, os.Rename(nested, nested+".away"))
	must(t, os.Mkdir(nested, 0o700))
	if p.copy() == nil {
		t.Error("a folder was taken for the session's file")
	}
	p.own(t, ".claude.json", "{}")
	must(t, os.Remove(nested))
	must(t, os.Rename(nested+".away", nested))
	must(t, p.copy())
	p.own(t, ".claude/.claude.json", "{}")
}

// A copy that cannot be looked at stays in the record until it can.
func TestCopyGrantsKilledThenLocked(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root looks in every folder")
	}
	p := newCopyHome(t)
	write(t, filepath.Join(p.user, "cfg/token"), "granted")
	must(t, p.copy("~/cfg"))
	fi, err := os.Stat(filepath.Join(p.home, "cfg/token"))
	must(t, err)
	must(t, writeRecord(p.record, []byte(comingLine("cfg/token", fi.ModTime(), fi.Size()))))
	must(t, os.Chmod(filepath.Join(p.home, "cfg"), 0))
	err = p.copy()
	must(t, os.Chmod(filepath.Join(p.home, "cfg"), 0o700))
	if err == nil {
		t.Error("a copy that could not be looked at was passed over")
	}
	must(t, p.copy())
	p.gone(t, "cfg/token")
}

// A folder that leads out of the home stops the call before it copies anything,
// and no later one once its grant is taken away.
func TestCopyGrantsLinkOutOnce(t *testing.T) {
	p := newCopyHome(t)
	write(t, filepath.Join(p.user, ".aws/config"), "granted")
	must(t, os.Symlink(t.TempDir(), filepath.Join(p.home, ".aws")))
	write(t, filepath.Join(p.user, "a"), "granted")
	if p.copy("~/a", "~/.aws/config") == nil {
		t.Fatal("a file was copied out of the home")
	}
	p.gone(t, "a")
	must(t, p.copy())
}

// A file that has fewer bytes than when it was checked is not copied.
func TestCopyFileShort(t *testing.T) {
	p := newCopyHome(t)
	src := filepath.Join(p.user, "a")
	write(t, src, "1234")
	root, err := os.OpenRoot(p.home)
	must(t, err)
	defer root.Close()
	must(t, copyFile(root, src, "whole", 4, 0o600))
	if copyFile(root, src, "short", 5, 0o600) == nil {
		t.Error("a file cut short was copied")
	}
}

// A refreshed file keeps the mode the session gave it, and nothing else is left
// in the home.
func TestCopyGrantsKeepsMode(t *testing.T) {
	p := newCopyHome(t)
	write(t, filepath.Join(p.user, "run.sh"), "one")
	age(t, filepath.Join(p.user, "run.sh"), time.Hour)
	must(t, p.copy("~/run.sh"))
	at := filepath.Join(p.home, "run.sh")
	must(t, os.Chmod(at, 0o700))
	write(t, filepath.Join(p.user, "run.sh"), "two")
	must(t, p.copy("~/run.sh"))
	p.own(t, "run.sh", "two")
	fi, err := os.Stat(at)
	must(t, err)
	if fi.Mode().Perm() != 0o700 {
		t.Errorf("the refreshed file's mode is %v, want 0700", fi.Mode())
	}
	if left, err := os.ReadDir(p.home); err != nil || len(left) != 1 {
		t.Errorf("the home holds %v, %v; want run.sh alone", left, err)
	}
}
