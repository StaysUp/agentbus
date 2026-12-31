package homefiles

import (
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

func (h textHome) write(texts map[string]string) (written []string) {
	h.t.Helper()
	w, err := WriteTexts(h.home, ".claude", h.record, texts)
	if err != nil {
		h.t.Fatal(err)
	}
	return w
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
	if err := os.WriteFile(at, []byte(text), 0o600); err != nil {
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
	left, err := filepath.Glob(filepath.Join(h.home, ".claude", ".agentbus-*"))
	if err != nil || len(left) != 0 {
		t.Errorf("left behind: %v %v", left, err)
	}
}

// TestWriteTextsGivesAFileOnce: whatever the agent does with a file it was
// given, and whatever the text becomes or if it is no longer given, the
// runner neither writes nor removes it, at any later turn.
func TestWriteTextsGivesAFileOnce(t *testing.T) {
	h := newTextHome(t)
	h.write(map[string]string{"changed.md": "v1", "removed.md": "v1", "same.md": "v1", "dropped.md": "v1"})
	h.put("changed.md", "the agent's")
	if err := os.Remove(filepath.Join(h.home, ".claude", "removed.md")); err != nil {
		t.Fatal(err)
	}
	for turn := range 3 {
		if w := h.write(map[string]string{"changed.md": "v2", "removed.md": "v2", "same.md": "v2"}); len(w) != 0 {
			t.Errorf("turn %d: written %v", turn, w)
		}
		for p, want := range map[string]string{"changed.md": "the agent's", "removed.md": "<none>", "same.md": "v1", "dropped.md": "v1"} {
			if got := h.read(p); got != want {
				t.Errorf("turn %d: %s is %q, want %q", turn, p, got, want)
			}
		}
	}
}

// TestWriteTextsLeavesWhatIsThere: a file of the agent's at a text's place
// stays, and the text is not given later either, when that file is gone. A
// draft of the agent's beside it stays too.
func TestWriteTextsLeavesWhatIsThere(t *testing.T) {
	h := newTextHome(t)
	h.put("a.md", "the agent's own")
	h.put("b.md.agentbus-new", "a draft")
	if w := h.write(map[string]string{"a.md": "package", "b.md": "package"}); !slices.Equal(w, []string{"b.md"}) {
		t.Fatalf("written %v", w)
	}
	if h.read("a.md") != "the agent's own" || h.read("b.md.agentbus-new") != "a draft" {
		t.Fatal("a file of the agent's was changed")
	}
	if err := os.Remove(filepath.Join(h.home, ".claude", "a.md")); err != nil {
		t.Fatal(err)
	}
	if w := h.write(map[string]string{"a.md": "package", "b.md": "package"}); len(w) != 0 {
		t.Errorf("written over what the agent decided: %v", w)
	}
}

// TestWriteTextsPerConfigFolder: an agent whose tool changed gets its files
// in the new tool's folder, and a file of its own there stays, whatever the
// other tool's folder was given.
func TestWriteTextsPerConfigFolder(t *testing.T) {
	h := newTextHome(t)
	h.write(map[string]string{"AGENTS.md": "text", "b.md": "text"})
	own := filepath.Join(h.home, ".codex", "AGENTS.md")
	if err := os.MkdirAll(filepath.Dir(own), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(own, []byte("text"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteTexts(h.home, ".codex", h.record, nil); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(own); err != nil || string(b) != "text" {
		t.Fatalf("the agent's file: %q %v", b, err)
	}
	w, err := WriteTexts(h.home, ".codex", h.record, map[string]string{"AGENTS.md": "new", "b.md": "text"})
	if err != nil || !slices.Equal(w, []string{"b.md"}) {
		t.Errorf("written %v %v", w, err)
	}
}

// TestWriteNewNeverReplaces: a file that comes to the place after the look
// at it, as from a turn that runs at the same time, is not replaced. Many
// writers race for one place: one text wins, whole, and only its writer says
// it wrote.
func TestWriteNewNeverReplaces(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for round := range 50 {
		rel := filepath.Join("d", strings.Repeat("x", round+1)+".md")
		var wg sync.WaitGroup
		var won [8]bool
		for i := range won {
			wg.Go(func() {
				ok, err := writeNew(root, rel, strings.Repeat(string(rune('a'+i)), 5000))
				if err != nil {
					t.Error(err)
				}
				won[i] = ok
			})
		}
		wg.Wait()
		b, err := root.ReadFile(rel)
		if err != nil {
			t.Fatal(err)
		}
		for i, ok := range won {
			if text := strings.Repeat(string(rune('a'+i)), 5000); ok != (string(b) == text) {
				t.Fatalf("round %d: writer %d says it wrote: %v, and the file is another's", round, i, ok)
			}
		}
	}
}

// TestWriteTextsNeverThroughALink: a link at a text's place, or at a folder
// on its way, is never written through, in the home or out of it, and stops
// no turn.
func TestWriteTextsNeverThroughALink(t *testing.T) {
	h := newTextHome(t)
	outside := filepath.Join(t.TempDir(), "target.md")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	inHome := filepath.Join(h.home, "other")
	for _, d := range []string{filepath.Join(h.home, ".claude"), inHome} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, to := range map[string]string{"CLAUDE.md": outside, "out": filepath.Dir(outside), "in": "../other"} {
		if err := os.Symlink(to, filepath.Join(h.home, ".claude", name)); err != nil {
			t.Fatal(err)
		}
	}
	if w := h.write(map[string]string{"CLAUDE.md": "x", "out/new.md": "x", "in/new.md": "x", "in/deep/new.md": "x"}); len(w) != 0 {
		t.Errorf("written through a link: %v", w)
	}
	for _, d := range []string{filepath.Dir(outside), inHome} {
		if _, err := os.Lstat(filepath.Join(d, "new.md")); err == nil {
			t.Errorf("a file made in %s through a link", d)
		}
	}
	if b, _ := os.ReadFile(outside); string(b) != "outside" {
		t.Fatalf("written through a link: %q", b)
	}
	// A config folder that leads out of the home stops the turn.
	if err := os.RemoveAll(filepath.Join(h.home, ".codex")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(h.home, ".codex")); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteTexts(h.home, ".codex", h.record, map[string]string{"new.md": "x"}); err == nil {
		t.Error("written into a config folder outside the home")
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

func TestWriteTextsRefusesAForeignRecord(t *testing.T) {
	h := newTextHome(t)
	if err := os.WriteFile(h.record, []byte("not a record\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteTexts(h.home, ".claude", h.record, map[string]string{"a.md": "a"}); err == nil {
		t.Error("a record it did not write was taken")
	}
}
