package homefiles

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

type fileHome struct {
	t            *testing.T
	home, record string
}

func newFileHome(t *testing.T) fileHome {
	d := t.TempDir()
	h := fileHome{t: t, home: filepath.Join(d, "home"), record: filepath.Join(d, "made", "a_1.memory")}
	for _, p := range []string{h.home, filepath.Dir(h.record)} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

// named is texts as an agent's files, and of what gives their bytes.
func named(texts map[string]string) map[string]File {
	out := map[string]File{}
	for p, t := range texts {
		out[p] = File{Hash: hashOf([]byte(t)), Size: int64(len(t))}
	}
	return out
}

func of(texts map[string]string) func(string) ([]byte, error) {
	return func(hash string) ([]byte, error) {
		for _, t := range texts {
			if hashOf([]byte(t)) == hash {
				return []byte(t), nil
			}
		}
		return nil, errors.New("no such file")
	}
}

// writeTexts is WriteFiles of files that hold texts.
func writeTexts(home, dir, record string, texts map[string]string) (Placed, error) {
	return WriteFiles(home, dir, record, named(texts), of(texts), removeAll)
}

// removeAll is the remove of a test that keeps no read-only folder.
func removeAll(r *os.Root, name string) error { return r.RemoveAll(name) }

// turn is one turn's start: what it wrote and what it kept.
func (h fileHome) turn(texts map[string]string) Placed {
	h.t.Helper()
	p, err := WriteFiles(h.home, ".claude", h.record, named(texts), of(texts), removeAll)
	if err != nil {
		h.t.Fatal(err)
	}
	return p
}

// write is turn for a start that keeps nothing.
func (h fileHome) write(texts map[string]string) (written []string) {
	h.t.Helper()
	p := h.turn(texts)
	if len(p.Kept) != 0 {
		h.t.Errorf("kept %v, want nothing", p.Kept)
	}
	return p.Written
}

// kept fails unless p kept these texts, each of the file at its path in the
// home, in order.
func (h fileHome) kept(p Placed, want ...[2]string) {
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

func (h fileHome) read(p string) string {
	h.t.Helper()
	b, err := os.ReadFile(filepath.Join(h.home, ".claude", p))
	if err != nil {
		return "<none>"
	}
	return string(b)
}

func (h fileHome) put(p, text string) {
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

func TestWriteFilesFirstTime(t *testing.T) {
	h := newFileHome(t)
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

// TestWriteFilesPerConfigFolder: a turn of another tool writes the files in
// that tool's folder, and leaves the first tool's to its own turns.
func TestWriteFilesPerConfigFolder(t *testing.T) {
	h := newFileHome(t)
	h.write(map[string]string{"a.md": "v1"})
	p, err := writeTexts(h.home, ".codex", h.record, map[string]string{"a.md": "v2"})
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

// TestWriteFilesControlOwnsTheFiles: an edit on control reaches the home and
// needs no keeping. One made in the home is kept and control's text is back. A
// file removed in the home is back too.
func TestWriteFilesControlOwnsTheFiles(t *testing.T) {
	h := newFileHome(t)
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

// TestWriteFilesHomeOfAnEarlierRelease: a record of paths alone, as 0.8.2
// wrote it, proves nothing, so a file that differs is kept, whoever wrote it.
// One that control does not name stays where it is.
func TestWriteFilesHomeOfAnEarlierRelease(t *testing.T) {
	h := newFileHome(t)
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

// TestWriteFilesRemovedOnControl: the runner's own file goes, one the home
// changed is kept, and one the runner never wrote is not touched.
func TestWriteFilesRemovedOnControl(t *testing.T) {
	h := newFileHome(t)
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

// TestWriteFilesEmptiedFolderGoes: a skill's folder goes with its last file, and
// the folders above it that are empty then. One that still holds a file, of
// control's or of the agent's own, stays, and so does the config folder.
func TestWriteFilesEmptiedFolderGoes(t *testing.T) {
	h := newFileHome(t)
	h.write(map[string]string{"skills/one/SKILL.md": "v1", "skills/one/bin/run.sh": "v1", "skills/two/SKILL.md": "v1", "skills/three/SKILL.md": "v1", "skills/three/b/c.md": "v1"})
	h.put("skills/two/own.txt", "the agent's")
	h.write(map[string]string{"skills/three/SKILL.md": "v1"})
	there := func(p string) bool {
		_, err := os.Lstat(filepath.Join(h.home, ".claude", p))
		return err == nil
	}
	for p, want := range map[string]bool{"skills/one": false, "skills/two": true, "skills/three": true, "skills/three/b": false} {
		if there(p) != want {
			t.Errorf("%s is there: %v, want %v", p, !want, want)
		}
	}
	if got := h.read("skills/two/own.txt"); got != "the agent's" {
		t.Errorf("the agent's own file is %q", got)
	}
	// Its last file, changed in the home: kept, and the folder goes.
	h.put("skills/three/SKILL.md", "changed")
	if err := os.Remove(filepath.Join(h.home, ".claude", "skills/two/own.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(h.home, ".claude", "skills/two")); err != nil {
		t.Fatal(err)
	}
	h.kept(h.turn(nil), [2]string{".claude/skills/three/SKILL.md", "changed"})
	if there("skills") || !there(".") {
		t.Error("the empty skills folder stayed, or the config folder went")
	}
}

// TestWriteFilesKeepsTheNewest: past MaxKept the oldest kept go, by the
// remove it is handed, and nothing else in the folder does.
func TestWriteFilesKeepsTheNewest(t *testing.T) {
	h := newFileHome(t)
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

// TestWriteFilesReadWholeMeanwhile: a turn that reads the file while control's
// edits arrive finds one text or the other, whole, at every read.
func TestWriteFilesReadWholeMeanwhile(t *testing.T) {
	h := newFileHome(t)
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

// TestWriteFilesLosesNoEditMadeMeanwhile: an agent that saves its file while
// turns start never loses a save: each is in place or kept. With the disk's
// swap, and with none, where the file is moved first.
func TestWriteFilesLosesNoEditMadeMeanwhile(t *testing.T) {
	for _, can := range []bool{true, false} {
		if !can {
			swap = func(int, string, int, string) error { return errors.ErrUnsupported }
			defer func() { swap = swapNames }()
		}
		h := newFileHome(t)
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

// TestWriteFilesNoSwap: on a disk with no swap the rule is the same.
func TestWriteFilesNoSwap(t *testing.T) {
	swap = func(int, string, int, string) error { return errors.ErrUnsupported }
	defer func() { swap = swapNames }()
	TestWriteFilesControlOwnsTheFiles(t)
	TestWriteFilesNeverThroughALink(t)
	TestWriteFilesReadOnlyFolders(t)
}

// TestWriteFilesNeverThroughALink: a link at a text's place, or at a folder on
// its way, is moved as itself, never written through, in the home or out of it.
func TestWriteFilesNeverThroughALink(t *testing.T) {
	h := newFileHome(t)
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
		h := newFileHome(t)
		to := t.TempDir()
		if name == KeptDir {
			if err := os.Mkdir(filepath.Join(h.home, ".codex"), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(to, filepath.Join(h.home, name)); err != nil {
			t.Fatal(err)
		}
		if _, err := writeTexts(h.home, ".codex", h.record, map[string]string{"new.md": "x"}); err == nil {
			t.Errorf("a %s that leads out of the home was used", name)
		}
		if ents, _ := os.ReadDir(to); len(ents) != 0 {
			t.Errorf("%s: written out of the home: %v", name, ents)
		}
	}
}

// TestWriteFilesReadOnlyFolders: folders the home made read-only, the config
// folder, one on the way and one at a file's place, stop nothing. A folder there
// is kept with what it holds.
func TestWriteFilesReadOnlyFolders(t *testing.T) {
	h := newFileHome(t)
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

// TestWriteFilesStoppedHalfway: a start stopped before it has written a file claims
// nothing. A file that was there with the very text control has is not the runner's
// then, and stays when control takes the text out.
func TestWriteFilesStoppedHalfway(t *testing.T) {
	h := newFileHome(t)
	h.put("a.md", "same")
	func() {
		defer func() { swap = swapNames; _ = recover() }()
		swap = func(int, string, int, string) error { panic("stopped") }
		_, _ = writeTexts(h.home, ".claude", h.record, map[string]string{"a.md": "same"})
		t.Fatal("the start was not stopped")
	}()
	if h.write(nil); h.read("a.md") != "same" {
		t.Errorf("a file the runner never wrote: %q", h.read("a.md"))
	}
}

func TestCheckFiles(t *testing.T) {
	one := named(map[string]string{"a": "x"})["a"]
	check := func(paths ...string) string {
		m := map[string]File{}
		for _, p := range paths {
			m[p] = one
		}
		return CheckFiles(m)
	}
	for _, p := range []string{"", "../x.md", "/abs.md", "a/../b.md", ".credentials.json", ".hidden.md", "a//b.md",
		"dir/.x/a.md", "a\\b.md", "./a.md", "a/", "a\nb.md", "a\x00b", "a\xff", strings.Repeat("a", 201)} {
		if check(p) == "" {
			t.Errorf("%q passed", p)
		}
	}
	for _, p := range []string{"CLAUDE.md", "AGENTS.md", "memory/MEMORY.md", "a/b/c.md", "skills/review/logo.png", strings.Repeat("a", 200)} {
		if why := check(p); why != "" {
			t.Errorf("%q: %s", p, why)
		}
	}
	for _, two := range [][2]string{{"CLAUDE.md", "claude.md"}, {"a.md", "a.md/b.md"}, {"A.md", "a.md/c/b.md"},
		{"caf\u00e9.md", "cafe\u0301.md"}, {"CAF\u00c9.md", "cafe\u0301.md"}, {"caf\u00e9.md", "cafe\u0301.md/b.md"},
		{"\u03c3.md", "\u03c2.md"}, {"S.md", "\u017f.md"}, {"\u03a3.md", "\u03c2.md/b.md"}} {
		if check(two[0], two[1]) == "" {
			t.Errorf("%v passed together", two)
		}
	}
	if why := check("M/a.md", "m/b.md", "m.md"); why != "" {
		t.Errorf("no clash: %s", why)
	}
	if CheckFiles(map[string]File{"a.md": {Hash: "x", Size: 1}}) == "" || CheckFiles(map[string]File{"a.md": {Hash: strings.ToUpper(one.Hash), Size: 1}}) == "" {
		t.Error("a hash that is none passed")
	}
}

// TestCheckFilesLimits: each limit holds what is at it and refuses one more,
// saying which limit it is.
func TestCheckFilesLimits(t *testing.T) {
	h := hashOf(nil)
	many := map[string]File{}
	for i := range MaxFiles {
		many[strconv.Itoa(i)+".md"] = File{Hash: h}
	}
	if why := CheckFiles(many); why != "" {
		t.Errorf("at the count: %s", why)
	}
	many["one more.md"] = File{Hash: h}
	if why := CheckFiles(many); why != TooMany {
		t.Errorf("over the count: %q", why)
	}
	if why := CheckFiles(map[string]File{"a.md": {h, MaxFileBytes}}); why != "" {
		t.Errorf("at one file's size: %s", why)
	}
	if why := CheckFiles(map[string]File{"a.md": {h, MaxFileBytes + 1}}); why != FileTooBig {
		t.Errorf("over one file's size: %q", why)
	}
	all := map[string]File{}
	for i := range MaxFilesBytes / MaxFileBytes {
		all[strconv.Itoa(i)+".md"] = File{h, MaxFileBytes}
	}
	if why := CheckFiles(all); why != "" {
		t.Errorf("at the whole size: %s", why)
	}
	all["one more.md"] = File{h, 1}
	if why := CheckFiles(all); why != AllTooBig {
		t.Errorf("over the whole size: %q", why)
	}
}

// TestWriteFilesFetchesOnlyWhatItWrites: a second start asks for nothing, one
// hash at two places is asked for once, and a file changed in the home or on
// control alone is asked for again.
func TestWriteFilesFetchesOnlyWhatItWrites(t *testing.T) {
	h := newFileHome(t)
	var asked []string
	start := func(texts map[string]string) Placed {
		t.Helper()
		asked = nil
		p, err := WriteFiles(h.home, ".claude", h.record, named(texts), func(hash string) ([]byte, error) {
			b, err := of(texts)(hash)
			asked = append(asked, string(b))
			return b, err
		}, removeAll)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	texts := map[string]string{"CLAUDE.md": "rules", "skills/a/logo.png": "\x00\xff\x00", "skills/b/logo.png": "\x00\xff\x00", "empty.md": ""}
	if start(texts); len(asked) != 3 {
		t.Errorf("a first start asked for %q", asked)
	}
	if h.read("skills/b/logo.png") != "\x00\xff\x00" {
		t.Errorf("a file that is not text: %q", h.read("skills/b/logo.png"))
	}
	if start(texts); len(asked) != 0 {
		t.Errorf("a second start asked for %q", asked)
	}
	h.put("CLAUDE.md", "the agent's")
	if p := start(texts); !slices.Equal(asked, []string{"rules"}) || len(p.Kept) != 1 {
		t.Errorf("after a change in the home it asked for %q and kept %v", asked, p.Kept)
	}
	texts["CLAUDE.md"] = "rules 2"
	if start(texts); !slices.Equal(asked, []string{"rules 2"}) {
		t.Errorf("after a change on control it asked for %q", asked)
	}
}

// TestWriteFilesNotGiven: a file that cannot be had, or that comes with other
// bytes, leaves the home as it was: no file is new, changed, kept or gone.
func TestWriteFilesNotGiven(t *testing.T) {
	for name, get := range map[string]func(string) ([]byte, error){
		"not had":     func(string) ([]byte, error) { return nil, errors.New("control could not give one") },
		"other bytes": func(string) ([]byte, error) { return []byte("other"), nil },
	} {
		h := newFileHome(t)
		was := map[string]string{"a.md": "v1", "gone.md": "v1"}
		h.write(was)
		h.put("z.md", "the agent's")
		now := map[string]string{"a.md": "v2", "z.md": "v2"}
		p, err := WriteFiles(h.home, ".claude", h.record, named(now), func(hash string) ([]byte, error) {
			if b, _ := of(now)(hash); string(b) == "v2" {
				return get(hash)
			}
			return nil, errors.New("asked for another")
		}, removeAll)
		var bad *FilesError
		if !errors.As(err, &bad) || len(p.Written)+len(p.Kept) != 0 {
			t.Errorf("%s: %+v %v", name, p, err)
		}
		if h.read("a.md") != "v1" || h.read("gone.md") != "v1" || h.read("z.md") != "the agent's" {
			t.Errorf("%s: the home changed: %q %q %q", name, h.read("a.md"), h.read("gone.md"), h.read("z.md"))
		}
	}
}

// TestWriteFilesKeepsAllOfOneStart: a start that keeps more than MaxKept loses
// none of them.
func TestWriteFilesKeepsAllOfOneStart(t *testing.T) {
	h := newFileHome(t)
	texts := map[string]string{}
	for i := range MaxKept + 5 {
		texts["m/"+strconv.Itoa(i)+".md"] = "control's"
	}
	h.write(texts)
	for p := range texts {
		h.put(p, "the agent's "+p)
	}
	p := h.turn(texts)
	if len(p.Kept) != len(texts) {
		t.Fatalf("kept %d of %d", len(p.Kept), len(texts))
	}
	for _, at := range p.Kept {
		if _, err := os.Lstat(filepath.Join(h.home, at)); err != nil {
			t.Errorf("%s is gone", at)
		}
	}
}

// TestWriteFilesChangedWhileItFetches: a turn that runs changes a file the home held
// as control has it while another is fetched. Nothing is asked of control once the
// home has begun to change, so a control that is gone by then stops no start halfway.
func TestWriteFilesChangedWhileItFetches(t *testing.T) {
	h := newFileHome(t)
	h.write(map[string]string{"a.md": "v1", "gone.md": "v1"})
	now := map[string]string{"a.md": "v1", "z.md": "new"}
	p, err := WriteFiles(h.home, ".claude", h.record, named(now), func(hash string) ([]byte, error) {
		b, err := of(now)(hash)
		if string(b) != "new" {
			return nil, errors.New("control is gone")
		}
		h.put("a.md", "the agent's")
		return b, err
	}, removeAll)
	if err != nil {
		t.Fatalf("%v; gone.md is %q, so the home had changed", err, h.read("gone.md"))
	}
	h.kept(p, [2]string{".claude/a.md", "the agent's"})
	if h.read("a.md") != "v1" || h.read("z.md") != "new" || h.read("gone.md") != "<none>" {
		t.Errorf("the home has %q %q %q", h.read("a.md"), h.read("z.md"), h.read("gone.md"))
	}
}
