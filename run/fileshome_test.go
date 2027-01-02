package run

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/homefiles"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/testwait"
)

// A home made anew, after the person moved the earlier one away, gets the
// agent's files: the record of what was written belongs to one home. The
// earlier home stays as it was.
func TestAHomeMadeAnewGetsItsFiles(t *testing.T) {
	t.Parallel()
	d := t.TempDir()
	homes := AgentHomes{Dir: filepath.Join(d, "agents"), Made: filepath.Join(d, "made")}
	agent := ids.AgentID("a_0123456789abcdef")
	ht := withFiles(homeTurn{}, map[string]string{"a.md": "text"})
	give := func() (string, []string) {
		t.Helper()
		dir, why := homes.Make(agent)
		if why != "" {
			t.Fatal(why)
		}
		w, err := homefiles.WriteFiles(dir, ".claude", homes.filesRecord(agent), ht.files, ht.file, (*os.Root).RemoveAll)
		if err != nil {
			t.Fatal(err)
		}
		return dir, w.Written
	}
	dir, w := give()
	if len(w) != 1 {
		t.Fatalf("a first home got %v", w)
	}
	if _, w := give(); len(w) != 0 {
		t.Fatalf("the same home got %v again", w)
	}
	old := filepath.Join(d, "moved")
	if err := os.Rename(dir, old); err != nil {
		t.Fatal(err)
	}
	if _, w := give(); len(w) != 1 {
		t.Errorf("a home made anew got %v, want a.md", w)
	}
	for _, h := range []string{dir, old} {
		if b, err := os.ReadFile(filepath.Join(h, ".claude", "a.md")); err != nil || string(b) != "text" {
			t.Errorf("%s: %q %v", h, b, err)
		}
	}
}

// A home that holds read-only files and a read-only folder in what it
// kept is cleared past the bound, and removed whole with its records.
func TestAHomeOfReadOnlyFilesIsRemoved(t *testing.T) {
	t.Parallel()
	e := homeLoginEngine(t)
	claude, _ := harness.Get("claude")
	agent := ids.AgentID("a_0123456789abcdef")
	start := func(text string) agentHomeSet {
		t.Helper()
		set := e.setUpAgentHome(agent, claude, nil, withFiles(homeTurn{login: harness.AgentLoginNone}, map[string]string{"m/a.md": text}), nil)
		if set.filesWhy != "" || set.why != "" {
			t.Fatal(set.filesWhy, set.why)
		}
		return set
	}
	set := start("v0")
	at := filepath.Join(set.dir, ".claude", "m", "a.md")
	// The agent puts a read-only folder, with a read-only folder in it, at the
	// file's place, before each of more turns than the home keeps of them.
	first := ""
	for range homefiles.MaxKept + 1 {
		// Now and then macOS has a file back at its name that was removed right after
		// a swap put it there (once in tens of thousands, 13.0.1, plain renameatx_np and
		// unlink, 2027-01-02): it is removed again.
		testwait.Until(t, "a folder at the file's place", func() bool {
			if err := os.Remove(at); err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
			err := os.MkdirAll(filepath.Join(at, "in", "deep"), 0o700)
			if err != nil && !errors.Is(err, syscall.ENOTDIR) {
				t.Fatal(err)
			}
			return err == nil
		})
		for _, d := range []string{filepath.Join(at, "in"), at} {
			if err := os.Chmod(d, 0o500); err != nil {
				t.Fatal(err)
			}
		}
		set = start("v0")
		if len(set.placed.Kept) != 1 {
			t.Fatalf("kept %v", set.placed.Kept)
		}
		if first == "" {
			first = set.placed.Kept[0]
		}
	}
	if _, err := os.Lstat(filepath.Join(set.dir, first)); err == nil {
		t.Errorf("%s, past the bound, is still there", first)
	}
	if err := e.RemoveAgentHome(agent); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(set.dir); err == nil {
		t.Error("the home is still there")
	}
	if left, _ := filepath.Glob(e.agentHomeRecord(agent) + "*"); len(left) != 0 {
		t.Errorf("records left: %v", left)
	}
}

// Two turns of one agent start at once in its one home with two texts, as when
// control's edit comes between them: each start works, the file is one of the
// two, whole, and nothing counts as the home's own change.
func TestTurnsAtOnceWriteOneHomesFiles(t *testing.T) {
	t.Parallel()
	e := homeLoginEngine(t)
	claude, _ := harness.Get("claude")
	texts := []string{strings.Repeat("a", 30000), strings.Repeat("b", 30000)}
	for range 50 {
		start := make(chan struct{})
		var wg sync.WaitGroup
		for _, text := range texts {
			wg.Go(func() {
				<-start
				set := e.setUpAgentHome(builtAgent, claude, nil, withFiles(homeTurn{login: harness.AgentLoginNone}, map[string]string{"CLAUDE.md": text}), nil)
				if set.filesWhy != "" || len(set.placed.Kept) != 0 {
					t.Errorf("%q kept %v", set.filesWhy, set.placed.Kept)
				}
				if b, err := os.ReadFile(filepath.Join(set.dir, ".claude", "CLAUDE.md")); err != nil || !slices.Contains(texts, string(b)) {
					t.Errorf("a turn reads %d bytes, %v", len(b), err)
				}
			})
		}
		close(start)
		wg.Wait()
	}
}
