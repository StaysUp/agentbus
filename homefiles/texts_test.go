package homefiles

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

type textHome struct {
	t            *testing.T
	home, record string
}

func newTextHome(t *testing.T) textHome {
	d := t.TempDir()
	h := textHome{t: t, home: filepath.Join(d, "home"), record: filepath.Join(d, "made", "a_1.memory")}
	for _, p := range []string{h.home, filepath.Dir(h.record)} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

// removeAll is the remove of a test that keeps no read-only folder.
func removeAll(r *os.Root, name string) error { return r.RemoveAll(name) }

// turn is one turn's start: what it wrote and what it kept.
func (h textHome) turn(texts map[string]string) Placed {
	h.t.Helper()
	p, err := WriteTexts(h.home, ".claude", h.record, texts, removeAll)
	if err != nil {
		h.t.Fatal(err)
	}
	return p
}

// write is turn for a start that keeps nothing.
func (h textHome) write(texts map[string]string) (written []string) {
	h.t.Helper()
	p := h.turn(texts)
	if len(p.Kept) != 0 {
		h.t.Errorf("kept %v, want nothing", p.Kept)
	}
	return p.Written
}

// kept fails unless p kept these texts, each of the file at its path in the
// home, in order.
func (h textHome) kept(p Placed, want ...[2]string) {
	h.t.Helper()
	if len(p.Kept) != len(want) {
		h.t.Fatalf("kept %v, want %v", p.Kept, want)
	}
	for i, at := range p.Kept {
		b, err := os.ReadFile(filepath.Join(h.home, at))
		if err != nil || string(b) != want[i][1] || !strings.HasPrefix(at, KeptDir+"/") || !strings.HasSuffix(at, "/"+want[i][0]) {
			h.t.Errorf("kept %s: %q %v, want %v", at, b, err, want[i])
		}
	}
}

func (h textHome) read(p string) string {
	h.t.Helper()
	b, err := os.ReadFile(filepath.Join(h.home, ".claude", p))
	if err != nil {
		return "<none>"
	}
	return string(b)
}

func (h textHome) put(p, text string) {
	h.t.Helper()
	at := filepath.Join(h.home, ".claude", p)
	if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(at+".tool", []byte(text), 0o600); err != nil {
		h.t.Fatal(err)
	}
	if err := os.Rename(at+".tool", at); err != nil { // as a tool may, past the read-only mode
		h.t.Fatal(err)
	}
}

func TestWriteTextsFirstTime(t *testing.T) {
	h := newTextHome(t)
	texts := map[string]string{"CLAUDE.md": "rules", "memory/notes.md": "notes"}
	if w := h.write(texts); !slices.Equal(w, []string{"CLAUDE.md", "memory/notes.md"}) {
		t.Fatalf("written %v", w)
	}
	if h.read("CLAUDE.md") != "rules" || h.read("memory/notes.md") != "notes" {
		t.Fatal("texts not in the home")
	}
	if w := h.write(texts); len(w) != 0 {
		t.Errorf("written again: %v", w)
	}
	// One added later is given then.
	texts["later.md"] = "later"
	if w := h.write(texts); !slices.Equal(w, []string{"later.md"}) || h.read("later.md") != "later" {
		t.Errorf("one added later: written %v", w)
	}
	ents, err := os.ReadDir(h.home)
	if err != nil || len(ents) != 1 {
		t.Errorf("left behind beside the config folder: %v %v", ents, err)
	}
	if fi, err := os.Stat(filepath.Join(h.home, ".claude", "CLAUDE.md")); err != nil || fi.Mode().Perm() != 0o400 {
		t.Errorf("not read-only: %v %v", fi, err)
	}
}

// TestWriteTextsPerConfigFolder: a turn of another tool writes the files in
// that tool's folder, and leaves the first tool's to its own turns.
func TestWriteTextsPerConfigFolder(t *testing.T) {
	h := newTextHome(t)
	h.write(map[string]string{"a.md": "v1"})
	p, err := WriteTexts(h.home, ".codex", h.record, map[string]string{"a.md": "v2"}, removeAll)
	if err != nil || !slices.Equal(p.Written, []string{"a.md"}) || h.read("a.md") != "v1" {
		t.Errorf("placed %+v %v, the first tool's %q", p, err, h.read("a.md"))
	}
	if b, err := os.ReadFile(filepath.Join(h.home, ".codex", "a.md")); err != nil || string(b) != "v2" {
		t.Errorf("the other tool's: %q %v", b, err)
	}
	if w := h.write(nil); len(w) != 0 || h.read("a.md") != "<none>" {
		t.Errorf("back on the first: written %v, a.md %q", w, h.read("a.md"))
	}
}

// TestWriteTextsControlOwnsTheFiles: an edit on control reaches the home and
// needs no keeping. One made in the home is kept and control's text is back. A
// file removed in the home is back too.
func TestWriteTextsControlOwnsTheFiles(t *testing.T) {
	h := newTextHome(t)
	h.write(map[string]string{"a.md": "v1", "m/b.md": "v1", "c.md": "v1"})
	if w := h.write(map[string]string{"a.md": "v2", "m/b.md": "v1", "c.md": "v1"}); !slices.Equal(w, []string{"a.md"}) || h.read("a.md") != "v2" {
		t.Fatalf("an edit on control: written %v, a.md %q", w, h.read("a.md"))
	}
	h.put("a.md", "the agent's a")
	h.put("m/b.md", "the agent's b")
	if err := os.Remove(filepath.Join(h.home, ".claude", "c.md")); err != nil {
		t.Fatal(err)
	}
	// a.md changed on both sides.
	texts := map[string]string{"a.md": "v3", "m/b.md": "v1", "c.md": "v1"}
	p := h.turn(texts)
	h.kept(p, [2]string{".claude/a.md", "the agent's a"}, [2]string{".claude/m/b.md", "the agent's b"})
	if !slices.Equal(p.Written, []string{"a.md", "c.md", "m/b.md"}) {
		t.Errorf("written %v", p.Written)
	}
	for f, want := range texts {
		if got := h.read(f); got != want {
			t.Errorf("%s is %q, want %q", f, got, want)
		}
	}
	if w := h.write(texts); len(w) != 0 {
		t.Errorf("written again: %v", w)
	}
	// The home edits its file to what control has next: nothing to keep.
	h.put("a.md", "v4")
	texts["a.md"] = "v4"
	h.write(texts)
}

// TestWriteTextsHomeOfAnEarlierRelease: a record of paths alone, as 0.8.2
// wrote it, proves nothing, so a file that differs is kept, whoever wrote it.
// One that control does not name stays where it is.
func TestWriteTextsHomeOfAnEarlierRelease(t *testing.T) {
	h := newTextHome(t)
	h.put("changed.md", "the agent's")
	h.put("same.md", "text")
	h.put("gone.md", "given once")
	if err := os.WriteFile(h.record, []byte(".claude/changed.md\n.claude/gone.md\n.claude/same.md\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	texts := map[string]string{"changed.md": "text", "same.md": "text"}
	h.kept(h.turn(texts), [2]string{".claude/changed.md", "the agent's"})
	if h.read("changed.md") != "text" || h.read("same.md") != "text" || h.read("gone.md") != "given once" {
		t.Errorf("changed %q same %q gone %q", h.read("changed.md"), h.read("same.md"), h.read("gone.md"))
	}
	if w := h.write(texts); len(w) != 0 {
		t.Errorf("written again: %v", w)
	}
}

// TestWriteTextsRemovedOnControl: the runner's own file goes, one the home
// changed is kept, and one the runner never wrote is not touched.
func TestWriteTextsRemovedOnControl(t *testing.T) {
	h := newTextHome(t)
	h.write(map[string]string{"own.md": "v1", "changed.md": "v1", "stays.md": "v1"})
	h.put("changed.md", "the agent's")
	h.put("agents.md", "never control's")
	h.kept(h.turn(map[string]string{"stays.md": "v1"}), [2]string{".claude/changed.md", "the agent's"})
	for f, want := range map[string]string{"own.md": "<none>", "changed.md": "<none>", "stays.md": "v1", "agents.md": "never control's"} {
		if got := h.read(f); got != want {
			t.Errorf("%s is %q, want %q", f, got, want)
		}
	}
	// A new file of the agent's at that place is its own.
	h.put("own.md", "the agent's later")
	h.write(map[string]string{"stays.md": "v1"})
	if h.read("own.md") != "the agent's later" {
		t.Error("a file of the agent's went")
	}
}

// TestWriteTextsKeepsTheNewest: past MaxKept the oldest kept go, by the
// remove it is handed, and nothing else in the folder does.
func TestWriteTextsKeepsTheNewest(t *testing.T) {
	h := newTextHome(t)
	texts := map[string]string{"a.md": "control's"}
	h.write(texts)
	own := filepath.Join(h.home, KeptDir, "notes")
	if err := os.MkdirAll(own, 0o700); err != nil {
		t.Fatal(err)
	}
	var all []string
	for i := range MaxKept + 3 {
		h.put("a.md", "edit "+strings.Repeat("x", i))
		p := h.turn(texts)
		if len(p.Kept) != 1 {
			t.Fatalf("edit %d kept %v", i, p.Kept)
		}
		all = append(all, p.Kept[0])
	}
	for i, at := range all {
		if _, err := os.Lstat(filepath.Join(h.home, at)); (err == nil) != (i >= 3) {
			t.Errorf("edit %d at %s: there %v", i, at, err == nil)
		}
	}
	if _, err := os.Lstat(own); err != nil {
		t.Errorf("another folder there went: %v", err)
	}
}

// TestWriteTextsReadWholeMeanwhile: a turn that reads the file while control's
// edits arrive finds one text or the other, whole, at every read.
func TestWriteTextsReadWholeMeanwhile(t *testing.T) {
	h := newTextHome(t)
	text := func(i int) map[string]string {
		return map[string]string{"a.md": strings.Repeat(string(rune('a'+i%2)), 40000)}
	}
	h.write(text(0))
	done := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
				}
				got := h.read("a.md")
				if got != text(0)["a.md"] && got != text(1)["a.md"] {
					t.Errorf("read %d bytes of no text: %.10q", len(got), got)
					return
				}
			}
		})
	}
	for i := range 300 {
		h.write(text(i + 1))
	}
	close(done)
	wg.Wait()
}

// TestWriteTextsLosesNoEditMadeMeanwhile: an agent that saves its file while
// turns start never loses a save: each is in place or kept. With the disk's
// swap, and with none, where the file is moved first.
func TestWriteTextsLosesNoEditMadeMeanwhile(t *testing.T) {
	for _, can := range []bool{true, false} {
		if !can {
			swap = func(int, string, int, string) error { return errors.ErrUnsupported }
			defer func() { swap = swapNames }()
		}
		h := newTextHome(t)
		const saves = 60 // fewer than MaxKept
		var wg sync.WaitGroup
		at := filepath.Join(h.home, ".claude", "a.md")
		h.write(map[string]string{"a.md": "control's 0"})
		// A save never replaces an earlier one itself: it waits until that is gone.
		saved := 0
		wg.Go(func() {
			for i := range saves {
				tmp := filepath.Join(h.home, "save")
				if err := os.WriteFile(tmp, []byte("save "+strings.Repeat("x", i)), 0o600); err != nil {
					t.Error(err)
					return
				}
				b, _ := os.ReadFile(at)
				if strings.HasPrefix(string(b), "save ") {
					continue // the last save is still there
				}
				if os.Rename(tmp, at) == nil {
					saved++
				}
			}
		})
		kept := 0
		for i := range 200 {
			kept += len(h.turn(map[string]string{"a.md": "control's " + strings.Repeat("y", i)}).Kept)
		}
		wg.Wait()
		kept += len(h.turn(map[string]string{"a.md": "last"}).Kept)
		if kept != saved || h.read("a.md") != "last" {
			t.Errorf("swap %v: %d saves, %d kept, a.md %q", can, saved, kept, h.read("a.md"))
		}
	}
}

// TestWriteTextsNoSwap: on a disk with no swap the rule is the same.
func TestWriteTextsNoSwap(t *testing.T) {
	swap = func(int, string, int, string) error { return errors.ErrUnsupported }
	defer func() { swap = swapNames }()
	TestWriteTextsControlOwnsTheFiles(t)
	TestWriteTextsNeverThroughALink(t)
	TestWriteTextsReadOnlyFolders(t)
}

// TestWriteTextsNeverThroughALink: a link at a text's place, or at a folder on
// its way, is moved as itself, never written through, in the home or out of it.
func TestWriteTextsNeverThroughALink(t *testing.T) {
	h := newTextHome(t)
	outside := filepath.Join(t.TempDir(), "target.md")
	inHome := filepath.Join(h.home, "other")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{filepath.Join(h.home, ".claude"), inHome} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	links := map[string]string{"CLAUDE.md": outside, "out": filepath.Dir(outside), "in": "../other"}
	for name, to := range links {
		if err := os.Symlink(to, filepath.Join(h.home, ".claude", name)); err != nil {
			t.Fatal(err)
		}
	}
	texts := map[string]string{"CLAUDE.md": "x", "out/new.md": "x", "in/new.md": "x", "in/deep/new.md": "x"}
	p := h.turn(texts)
	if len(p.Kept) != len(links) {
		t.Errorf("kept %v, want the 3 links", p.Kept)
	}
	for _, at := range p.Kept {
		if to, err := os.Readlink(filepath.Join(h.home, at)); err != nil || to != links[filepath.Base(at)] {
			t.Errorf("kept %s: a link to %q, %v", at, to, err)
		}
	}
	for f, want := range texts {
		fi, err := os.Lstat(filepath.Join(h.home, ".claude", f))
		if err != nil || !fi.Mode().IsRegular() || h.read(f) != want {
			t.Errorf("%s: %v %v", f, fi, err)
		}
	}
	if ents, _ := os.ReadDir(inHome); len(ents) != 0 {
		t.Errorf("written through a link in the home: %v", ents)
	}
	if ents, _ := os.ReadDir(filepath.Dir(outside)); len(ents) != 1 {
		t.Errorf("written through a link out of the home: %v", ents)
	}
	if b, _ := os.ReadFile(outside); string(b) != "outside" {
		t.Fatalf("written through a link: %q", b)
	}
	// A config folder, or a memory-kept, that leads out of the home stops the
	// turn, and nothing is written or moved there.
	for _, name := range []string{".codex", KeptDir} {
		h := newTextHome(t)
		to := t.TempDir()
		if name == KeptDir {
			if err := os.Mkdir(filepath.Join(h.home, ".codex"), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(to, filepath.Join(h.home, name)); err != nil {
			t.Fatal(err)
		}
		if _, err := WriteTexts(h.home, ".codex", h.record, map[string]string{"new.md": "x"}, removeAll); err == nil {
			t.Errorf("a %s that leads out of the home was used", name)
		}
		if ents, _ := os.ReadDir(to); len(ents) != 0 {
			t.Errorf("%s: written out of the home: %v", name, ents)
		}
	}
}

// TestWriteTextsReadOnlyFolders: folders the home made read-only, the config
// folder, one on the way and one at a file's place, stop nothing. A folder there
// is kept with what it holds.
func TestWriteTextsReadOnlyFolders(t *testing.T) {
	h := newTextHome(t)
	h.write(map[string]string{"m/a.md": "v1", "top.md": "v1", "gone.md": "v1"})
	h.put("b.md/inside.md", "the agent's")
	for _, d := range []string{"m", "b.md", "."} {
		if err := os.Chmod(filepath.Join(h.home, ".claude", d), 0o500); err != nil {
			t.Fatal(err)
		}
	}
	p := h.turn(map[string]string{"m/a.md": "v2", "b.md": "v2", "top.md": "v2"})
	if len(p.Kept) != 1 || h.read("m/a.md") != "v2" || h.read("b.md") != "v2" || h.read("top.md") != "v2" {
		t.Fatalf("kept %v, m/a.md %q, b.md %q, top.md %q", p.Kept, h.read("m/a.md"), h.read("b.md"), h.read("top.md"))
	}
	if _, err := os.Lstat(filepath.Join(h.home, ".claude", "gone.md")); err == nil {
		t.Error("a file control no longer has is still there")
	}
	if b, err := os.ReadFile(filepath.Join(h.home, p.Kept[0], "inside.md")); err != nil || string(b) != "the agent's" {
		t.Errorf("what the folder held: %q %v", b, err)
	}
}

// TestWriteTextsRecordedFirst: what a start is about to write is in the record
// before any file changes. So a file it wrote, whose record could not be saved
// after, is still known as the runner's: taken out on control it leaves the home,
// and is not kept as the home's own.
func TestWriteTextsRecordedFirst(t *testing.T) {
	h := newTextHome(t)
	h.write(map[string]string{"old.md": "v1"})
	texts := map[string]string{"old.md": "v2", "new.md": "v1"}

	// The record cannot be saved at all: no file changes.
	if err := os.Mkdir(h.record+".new", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.record+".new", "x"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := WriteTexts(h.home, ".claude", h.record, texts, removeAll)
	if err == nil || len(p.Written) != 0 || h.read("old.md") != "v1" || h.read("new.md") != "<none>" {
		t.Fatalf("no record: %+v %v, old.md %q, new.md %q", p, err, h.read("old.md"), h.read("new.md"))
	}
	if err := os.RemoveAll(h.record + ".new"); err != nil {
		t.Fatal(err)
	}

	// It cannot be saved a second time, once the files have changed.
	saves := 0
	saveRecord = func(p string, b []byte) error {
		if saves++; saves > 1 {
			return errors.New("full")
		}
		return writeRecord(p, b)
	}
	defer func() { saveRecord = writeRecord }()
	if _, err := WriteTexts(h.home, ".claude", h.record, texts, removeAll); err == nil || saves != 2 || h.read("old.md") != "v2" {
		t.Fatalf("%v after %d saves, old.md %q", err, saves, h.read("old.md"))
	}
	saveRecord = writeRecord
	if w := h.write(nil); len(w) != 0 || h.read("old.md") != "<none>" || h.read("new.md") != "<none>" {
		t.Errorf("taken out on control: written %v, old.md %q, new.md %q", w, h.read("old.md"), h.read("new.md"))
	}
}

// TestWriteTextsInstructionFile: a start may write one file more than an agent
// saves, its tool's instruction file, and as much text again.
func TestWriteTextsInstructionFile(t *testing.T) {
	h := newTextHome(t)
	texts := map[string]string{"AGENTS.md": strings.Repeat("r", MaxTextBytes)}
	for i := range MaxTexts {
		texts[strings.Repeat("a", i+1)+".md"] = strings.Repeat("x", MaxTextBytes/MaxTexts)
	}
	if CheckTexts(texts) == "" {
		t.Error("an agent may save as much")
	}
	if w := h.write(texts); len(w) != MaxTexts+1 {
		t.Errorf("written %d files", len(w))
	}
	if w := h.write(texts); len(w) != 0 {
		t.Errorf("written again: %v", w)
	}
}

func TestCheckTexts(t *testing.T) {
	for _, p := range []string{"", "../x.md", "/abs.md", "a/../b.md", ".credentials.json", ".hidden.md", "a//b.md",
		"settings.json", "dir/.x/a.md", "a\\b.md", "./a.md"} {
		if CheckTexts(map[string]string{p: "x"}) == "" {
			t.Errorf("%q passed", p)
		}
	}
	for _, p := range []string{"CLAUDE.md", "AGENTS.md", "memory/MEMORY.md", "a/b/c.md"} {
		if why := CheckTexts(map[string]string{p: "x"}); why != "" {
			t.Errorf("%q: %s", p, why)
		}
	}
	for _, two := range [][2]string{{"CLAUDE.md", "claude.md"}, {"a.md", "a.md/b.md"}, {"A.md", "a.md/c/b.md"},
		{"caf\u00e9.md", "cafe\u0301.md"}, {"CAF\u00c9.md", "cafe\u0301.md"}, {"caf\u00e9.md", "cafe\u0301.md/b.md"}} {
		if CheckTexts(map[string]string{two[0]: "x", two[1]: "x"}) == "" {
			t.Errorf("%v passed together", two)
		}
	}
	if why := CheckTexts(map[string]string{"M/a.md": "x", "m/b.md": "x", "m.md": "x"}); why != "" {
		t.Errorf("no clash: %s", why)
	}
	many := map[string]string{}
	for i := range MaxTexts + 1 {
		many[strings.Repeat("a", i+1)+".md"] = "x"
	}
	if CheckTexts(many) == "" {
		t.Error("too many passed")
	}
	if CheckTexts(map[string]string{"a.md": strings.Repeat("x", MaxTextBytes+1)}) == "" {
		t.Error("too big passed")
	}
	if CheckTexts(map[string]string{"a.md": "x\x00"}) == "" {
		t.Error("a NUL passed")
	}
}
