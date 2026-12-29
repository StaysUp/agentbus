package homefiles

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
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

func (h textHome) write(texts map[string]string) (written, kept []string) {
	h.t.Helper()
	w, k, err := WriteTexts(h.home, ".claude", h.record, texts)
	if err != nil {
		h.t.Fatal(err)
	}
	return w, k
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
	w, k := h.write(map[string]string{"CLAUDE.md": "rules", "memory/notes.md": "notes"})
	if !slices.Equal(w, []string{"CLAUDE.md", "memory/notes.md"}) || len(k) != 0 {
		t.Fatalf("written %v kept %v", w, k)
	}
	if h.read("CLAUDE.md") != "rules" || h.read("memory/notes.md") != "notes" {
		t.Fatal("texts not in the home")
	}
	// The same texts again: nothing written.
	if w, _ := h.write(map[string]string{"CLAUDE.md": "rules", "memory/notes.md": "notes"}); len(w) != 0 {
		t.Errorf("written again: %v", w)
	}
}

// TestWriteTextsNeverOverwritesTheAgents: a file the agent changed stays,
// whatever new text the agent's fields give, and is never touched again,
// even when it later holds the runner's old text.
func TestWriteTextsNeverOverwritesTheAgents(t *testing.T) {
	h := newTextHome(t)
	h.write(map[string]string{"memory/MEMORY.md": "index v1"})
	h.put("memory/MEMORY.md", "index v1\n- the agent's own line")
	w, k := h.write(map[string]string{"memory/MEMORY.md": "index v2"})
	if len(w) != 0 || !slices.Equal(k, []string{"memory/MEMORY.md"}) {
		t.Fatalf("written %v kept %v", w, k)
	}
	if got := h.read("memory/MEMORY.md"); got != "index v1\n- the agent's own line" {
		t.Fatalf("the agent's file is %q", got)
	}
	h.put("memory/MEMORY.md", "index v1")
	if w, _ := h.write(map[string]string{"memory/MEMORY.md": "index v3"}); len(w) != 0 || h.read("memory/MEMORY.md") != "index v1" {
		t.Errorf("a file the agent once changed was written again: %v", w)
	}
}

func TestWriteTextsReplacesAnUnchangedOne(t *testing.T) {
	h := newTextHome(t)
	h.write(map[string]string{"CLAUDE.md": "v1"})
	w, _ := h.write(map[string]string{"CLAUDE.md": "v2"})
	if !slices.Equal(w, []string{"CLAUDE.md"}) || h.read("CLAUDE.md") != "v2" {
		t.Fatalf("written %v, file %q", w, h.read("CLAUDE.md"))
	}
}

func TestWriteTextsLeavesWhatItDidNotWrite(t *testing.T) {
	h := newTextHome(t)
	h.put("CLAUDE.md", "the agent's own")
	w, k := h.write(map[string]string{"CLAUDE.md": "package text"})
	if len(w) != 0 || !slices.Equal(k, []string{"CLAUDE.md"}) || h.read("CLAUDE.md") != "the agent's own" {
		t.Fatalf("written %v kept %v file %q", w, k, h.read("CLAUDE.md"))
	}
}

func TestWriteTextsRemovesADroppedOne(t *testing.T) {
	h := newTextHome(t)
	h.write(map[string]string{"a.md": "a", "b.md": "b"})
	h.put("b.md", "the agent's b")
	h.write(map[string]string{})
	if h.read("a.md") != "<none>" {
		t.Error("a dropped, unchanged file stayed")
	}
	if h.read("b.md") != "the agent's b" {
		t.Error("a dropped file the agent changed was removed")
	}
}

func TestWriteTextsLeavesARemovedOne(t *testing.T) {
	h := newTextHome(t)
	h.write(map[string]string{"a.md": "a"})
	if err := os.Remove(filepath.Join(h.home, ".claude", "a.md")); err != nil {
		t.Fatal(err)
	}
	if w, k := h.write(map[string]string{"a.md": "a2"}); len(w) != 0 || !slices.Equal(k, []string{"a.md"}) || h.read("a.md") != "<none>" {
		t.Errorf("a file the agent removed came back: written %v kept %v", w, k)
	}
}

// TestWriteTextsNeverThroughALink: a link at a text's place, or at a folder
// on its way, is never written through.
func TestWriteTextsNeverThroughALink(t *testing.T) {
	h := newTextHome(t)
	outside := filepath.Join(t.TempDir(), "target.md")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(h.home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(h.home, ".claude", "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(h.home, ".claude", "memory")); err != nil {
		t.Fatal(err)
	}
	_, k, err := WriteTexts(h.home, ".claude", h.record, map[string]string{"CLAUDE.md": "x"})
	if err != nil || !slices.Equal(k, []string{"CLAUDE.md"}) {
		t.Fatalf("kept %v err %v", k, err)
	}
	if w, _, _ := WriteTexts(h.home, ".claude", h.record, map[string]string{"memory/target.md": "x", "memory/new.md": "x"}); len(w) != 0 {
		t.Errorf("written through a linked folder: %v", w)
	}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(outside), "new.md")); err == nil {
		t.Error("a file made through a linked folder")
	}
	if b, _ := os.ReadFile(outside); string(b) != "outside" {
		t.Fatalf("written through a link: %q", b)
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
	if _, _, err := WriteTexts(h.home, ".claude", h.record, map[string]string{"a.md": "a"}); err == nil {
		t.Error("a record it did not write was taken")
	}
}
