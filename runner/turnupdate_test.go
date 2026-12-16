package runner

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/staysup/agentbus/workspace"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/blobs"
	"github.com/staysup/agentbus/connector"
	"github.com/staysup/agentbus/folders"
	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
)

// An ask is heard once however many heartbeats repeat it; the base comes
// from the first; a note the runner gives itself has an id below zero, so
// it is no note of control's.
func TestUpdateAskHeardOnce(t *testing.T) {
	at := &attempt{}
	at.heardUpdate(&queue.UpdateAsk{Asks: 1, Base: "update.1.theirs"})
	at.heardUpdate(&queue.UpdateAsk{Asks: 1, Base: "other"})
	at.heardUpdate(nil)
	if at.updAsks != 1 || at.updBase != "update.1.theirs" {
		t.Fatalf("heard %d asks, base %q", at.updAsks, at.updBase)
	}
	at.heardUpdate(&queue.UpdateAsk{Asks: 2})
	if at.updAsks != 2 {
		t.Fatalf("a second ask: %d", at.updAsks)
	}
	at.localNote("answer one")
	at.localNote("answer two")
	got := at.takeNotes(nil)
	if len(got) != 2 || got[0].Note != -1 || got[1].Note != -2 {
		t.Fatalf("local notes %+v", got)
	}
}

// updateWorld is a person's folder with a.txt, a copy of it, and what a
// runner of its machine needs to update the copy and send a turn's end:
// the folder registry, control's blob store, and where ends are kept.
type updateWorld struct {
	folder, workdir, finishes string
	reg                       *folders.Registry
	store                     *blobs.Store
	space                     *isolation.Space
	spec                      queue.Spec
}

func newUpdateWorld(t *testing.T) *updateWorld {
	t.Helper()
	return newUpdateWorldWith(t, nil)
}

// newUpdateWorldWith is newUpdateWorld, with the folder set up by first
// before its copy is made.
func newUpdateWorldWith(t *testing.T, first func(folder string)) *updateWorld {
	t.Helper()
	dir := t.TempDir()
	w := &updateWorld{folder: filepath.Join(dir, "folder"), workdir: filepath.Join(dir, "copies"), finishes: filepath.Join(dir, "finishes")}
	if err := os.MkdirAll(w.folder, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(w.folder, "a.txt"), "line1\nline2\nline3\n")
	if first != nil {
		first(w.folder)
	}
	var err error
	if w.reg, err = folders.Open(filepath.Join(dir, "folders.json")); err != nil {
		t.Fatal(err)
	}
	ref, err := w.reg.Register(w.folder)
	if err != nil {
		t.Fatal(err)
	}
	if w.store, err = blobs.Open(filepath.Join(dir, "blobs")); err != nil {
		t.Fatal(err)
	}
	b, _ := isolation.Get(isolation.Copy)
	if w.space, err = b.Open(isolation.Request{ID: "ws_1", Workdir: w.workdir, Folder: w.folder, Ref: ref}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close(w.space) })
	if !w.space.Shadow {
		t.Skip("the copy made no private git on this disk")
	}
	w.spec = queue.Spec{Harness: "claude", FolderRef: ref, Machine: w.reg.Machine(), Isolate: true}
	return w
}

// runner is a runner of the world's machine, with nothing in memory, that
// talks to control and puts blobs in sink.
func (w *updateWorld) runner(t *testing.T, control http.Handler, sink blobs.Sink) *Runner {
	t.Helper()
	srv := httptest.NewServer(control)
	t.Cleanup(srv.Close)
	return &Runner{cfg: Config{Queue: srv.URL, Finishes: w.finishes, Workdir: w.workdir, Folders: w.reg,
		Lender: &connector.Connector{Folders: w.reg}, BlobSink: sink, Logf: t.Logf},
		short: srv.Client(), token: "tok", heartbeat: time.Hour}
}

// attempt is the attempt of the one turn that runs in the world's copy.
func (w *updateWorld) attempt(r *Runner) *attempt {
	at := &attempt{r: r, job: queue.Job{ID: "job_1", Kind: queue.KindTurn, Turn: "t_1", Session: "s1", Spec: w.spec},
		session: "s1", space: w.space, start: isolation.Base, cancel: make(chan struct{}), stale: make(chan struct{})}
	at.a.ID, at.a.Number = "att_1", 1
	r.equip(w.space)
	return at
}

// finishes is a control that answers every call, and keeps each finish.
type finishes struct {
	mu   sync.Mutex
	sent []jobs.FinishCall
	// asks, when set, is what control says of the turn's update asks on a
	// heartbeat.
	asks int
}

func (f *finishes) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/finish") {
		var c jobs.FinishCall
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &c)
		f.mu.Lock()
		f.sent = append(f.sent, c)
		f.mu.Unlock()
		json.NewEncoder(w).Encode(queue.Job{})
		return
	}
	f.mu.Lock()
	asks := f.asks
	f.mu.Unlock()
	if strings.HasSuffix(r.URL.Path, "/heartbeat") && asks > 0 {
		json.NewEncoder(w).Encode(jobs.AttemptBeat{Update: &queue.UpdateAsk{Asks: asks}})
		return
	}
	w.Write([]byte(`{}`))
}

// only is the one finish sent. A finish whose answer came late is sent
// again, as the protocol allows (control stores it once): every send must
// then say the same.
func (f *finishes) only(t *testing.T) (jobs.FinishCall, queue.Result) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sent) == 0 {
		t.Fatal("no finish was sent")
	}
	for _, c := range f.sent[1:] {
		if c.Status != f.sent[0].Status || c.Reason != f.sent[0].Reason || string(c.Result) != string(f.sent[0].Result) {
			t.Fatalf("the finish sent again differs:\n%s %s\n%s %s", f.sent[0].Status, f.sent[0].Result, c.Status, c.Result)
		}
	}
	res, err := queue.ReadResult(f.sent[0].Result)
	if err != nil {
		t.Fatal(err)
	}
	return f.sent[0], res
}

// updated runs the turn up to its end with one update in it: an edit, the
// folder moving on, the agent's ask answered at its next call, one more
// edit. It answers the note the agent got.
func (w *updateWorld) updated(t *testing.T, at *attempt) string {
	t.Helper()
	write(t, filepath.Join(w.space.Dir, "mine.txt"), "mine\n")
	write(t, filepath.Join(w.folder, "theirs.txt"), "from the folder\n")
	at.heardUpdate(&queue.UpdateAsk{Asks: 1})
	at.updateIfAsked()
	notes := at.takeNotes(nil)
	if len(notes) != 1 {
		t.Fatalf("notes after the update: %+v", notes)
	}
	write(t, filepath.Join(w.space.Dir, "mine2.txt"), "after the update\n")
	return notes[0].Text
}

// A runner that stops once its turn's end is kept, before control answered
// the finish: the runner that starts next knows nothing but the kept end
// and the copy, and still sends the merge with it (review
// t_a0ad5e09395fba35 P2: the merge lived in the first runner's memory, so
// the copy held it and control never heard). What a merge did is read from
// the copy's private git.
func TestUpdateSurvivesARunnerRestart(t *testing.T) {
	w := newUpdateWorld(t)
	first := w.runner(t, http.NotFoundHandler(), w.store)
	at := w.attempt(first)
	if note := w.updated(t, at); !strings.Contains(note, "AgentBus took your folder's changes into your files: 1 file (theirs.txt).") {
		t.Fatalf("the agent was told %q", note)
	}
	// The first runner's last act: its end, kept on disk. Then it is gone.
	at.agentEnded()
	at.localChanges()
	first.keep(at, queue.Finish{Status: queue.Finished, Session: "s1", Result: []byte(`{"state":"finished"}`)})

	control := &finishes{}
	second := w.runner(t, control, w.store)
	var wg sync.WaitGroup
	second.sendKept(context.Background(), &wg)
	wg.Wait()
	call, res := control.only(t)
	if call.Status != queue.Finished || res.Changeset == "" {
		t.Fatalf("the end sent: %s %s", call.Status, call.Result)
	}
	if len(res.Updates) != 1 {
		t.Fatalf("the end carries %d updates, want the merge: %s", len(res.Updates), call.Result)
	}
	u := res.Updates[0]
	recs, err := isolation.UpdatesBetween(w.space, isolation.Base, "")
	if err != nil || len(recs) != 1 {
		t.Fatalf("the copy's records: %+v, %v", recs, err)
	}
	if u.From == "" || u.To == "" || u.TheirsCheckpoint != recs[0].Theirs || u.MergedCheckpoint != recs[0].Merged {
		t.Fatalf("the update sent %+v, want the copy's %+v with both changesets", u, recs[0])
	}
	if missing, err := w.store.Missing(context.Background(), []string{u.From, u.To, res.Changeset}); err != nil || len(missing) != 0 {
		t.Fatalf("control's store misses %v (%v)", missing, err)
	}
	// The turn's own changes are its two edits, never the folder's file.
	var own []string
	for _, f := range res.Changes.Files {
		own = append(own, f.Path)
	}
	if !slices.Equal(own, []string{"mine.txt", "mine2.txt"}) {
		t.Fatalf("the turn's own changes: %v", own)
	}
}

// A merge whose conflict-marker list was made before a stop keeps it to the
// turn's end: the list is in the record, so the end names the files and an
// apply checks them (review t_a0ad5e09395fba35 P1).
func TestUpdateEndCarriesTheMarkerList(t *testing.T) {
	w := newUpdateWorld(t)
	control := &finishes{}
	r := w.runner(t, control, w.store)
	at := w.attempt(r)
	write(t, filepath.Join(w.space.Dir, "a.txt"), "OURS\nline2\nline3\n")
	write(t, filepath.Join(w.folder, "a.txt"), "FOLDER\nline2\nline3\n")
	at.heardUpdate(&queue.UpdateAsk{Asks: 1})
	at.updateIfAsked()
	if notes := at.takeNotes(nil); len(notes) != 1 || !strings.Contains(notes[0].Text, "between conflict markers (<<<<<<< and >>>>>>>): a.txt.") {
		t.Fatalf("the agent was told %+v", notes)
	}
	at.finish(context.Background(), queue.Finish{Status: queue.Finished, Session: "s1", Result: []byte(`{"state":"finished"}`)})
	_, res := control.only(t)
	if len(res.Updates) != 1 || !slices.Equal(res.Updates[0].Unresolved, []string{"a.txt"}) {
		t.Fatalf("the end's updates: %+v, want a.txt unresolved", res.Updates)
	}
}

// noGit fails when text an agent reads says git or names a place of the
// runner's own (agents get no exposure to git: plans/DESIGN_one_writer.md).
func noGit(t *testing.T, text string, places ...string) {
	t.Helper()
	if strings.Contains(strings.ToLower(text), "git") {
		t.Errorf("the agent is told of git:\n%s", text)
	}
	for _, p := range places {
		if strings.Contains(text, p) {
			t.Errorf("the agent is told of %s:\n%s", p, text)
		}
	}
}

// The notes of a turn's update, as its agent reads them, never say git and
// never name the copy's private git or any place around it: a clean update,
// one with conflict markers, one with nothing to take in.
func TestUpdateNotesNeverSayGit(t *testing.T) {
	w := newUpdateWorld(t)
	r := w.runner(t, &finishes{}, w.store)
	at := w.attempt(r)
	told := w.updated(t, at)
	write(t, filepath.Join(w.space.Dir, "a.txt"), "OURS\nline2\nline3\n")
	write(t, filepath.Join(w.folder, "a.txt"), "FOLDER\nline2\nline3\n")
	for i := 2; i <= 3; i++ { // the conflict, then nothing new
		at.heardUpdate(&queue.UpdateAsk{Asks: i})
		at.updateIfAsked()
		for _, n := range at.takeNotes(nil) {
			told += "\n" + n.Text
		}
	}
	for _, want := range []string{"took your folder's changes into your files", "between conflict markers", "no changes to take in"} {
		if !strings.Contains(told, want) {
			t.Fatalf("the notes lack %q:\n%s", want, told)
		}
	}
	noGit(t, told, w.workdir, filepath.Dir(w.workdir))
}

// What an update kept reaches the agent as words, never as a place to read
// or a command to run. A short text is in the note itself; a long one is
// cut with a plain line; content that is not text is named; and the next
// update_files' answer gives what a note could not show whole.
func TestKeptContentIsGivenInWords(t *testing.T) {
	long := strings.Repeat("0123456789abcde\n", (keptInNote/16)+10)
	huge := make([]byte, keptInAnswer+1)
	contents := map[string][]byte{
		"1111111111111111111111111111111111111111": []byte("written at the last moment\n"),
		"2222222222222222222222222222222222222222": []byte(long),
		"3333333333333333333333333333333333333333": {0, 1, 2, 0xff},
		"4444444444444444444444444444444444444444": []byte("b.txt"),
		"5555555555555555555555555555555555555555": huge,
	}
	// Two that cannot be read while the note is made, and can be later.
	late := map[string][]byte{
		"7777777777777777777777777777777777777777": []byte("short, never shown\n"),
		"8888888888888888888888888888888888888888": []byte("c.txt"),
	}
	read := func(k isolation.Kept) ([]byte, error) {
		c, ok := contents[k.Blob]
		if !ok {
			return nil, errors.New("gone")
		}
		return c, nil
	}
	shownWhole := map[string]bool{}
	seen := func(k isolation.Kept, shown bool) bool {
		if shown {
			shownWhole[keptKey(k)] = true
		}
		return shownWhole[keptKey(k)]
	}
	kept := []isolation.Kept{
		{Path: "a.txt", Blob: "1111111111111111111111111111111111111111", Mode: "0644"},
		{Path: "big.txt", Blob: "2222222222222222222222222222222222222222", Mode: "0644"},
		{Path: "bin.dat", Blob: "3333333333333333333333333333333333333333", Mode: "0644"},
		{Path: "link", Blob: "4444444444444444444444444444444444444444", Link: true},
		{Path: "huge.dat", Blob: "5555555555555555555555555555555555555555", Mode: "0644"},
		{Path: "lost.txt", Blob: "6666666666666666666666666666666666666666", Mode: "0644"},
		{Path: "late.txt", Blob: "7777777777777777777777777777777777777777", Mode: "0644"},
		{Path: "late-link", Blob: "8888888888888888888888888888888888888888", Link: true},
	}
	note := leftText([]string{"a.txt", "big.txt", "bin.dat", "huge.dat", "link", "lost.txt"}, kept, read, seen)
	for _, want := range []string{
		"6 files changed while AgentBus was taking the folder's changes in (a command of yours may still run): a.txt, big.txt, bin.dat, huge.dat, link, lost.txt.",
		"What a.txt held when it was replaced is saved outside your files, so it never reaches the person's folder. It held:\n----- a.txt, as it was -----\nwritten at the last moment\n----- end of a.txt -----\n",
		"What big.txt held when it was replaced is saved outside your files, so it never reaches the person's folder. Its first part:\n----- big.txt, as it was -----\n0123456789abcde\n",
		"\n----- cut here: " + strconv.Itoa(len(long)-keptInNote) + " bytes more -----\n----- end of big.txt -----\nCall update_files again and its answer gives all of it.",
		"What bin.dat held when it was replaced is saved outside your files, so it never reaches the person's folder. It is not text (4 bytes). Call update_files again and its answer gives it.",
		`The link link pointed at "b.txt" when it was replaced.`,
		"AgentBus could not read it back just now. Call update_files again and its answer gives it.",
		"Take what you need from there into your files. Look at these files before you go on.",
	} {
		if !strings.Contains(note, want) {
			t.Errorf("the note lacks %q:\n%.600s", want, note)
		}
	}
	if len(note) > keptInNote+8<<10 {
		t.Errorf("the note is %d bytes: the long text was not cut", len(note))
	}
	for _, k := range kept {
		if strings.Contains(note, k.Blob) {
			t.Errorf("the note names the kept content's id %s", k.Blob)
		}
	}
	noGit(t, note)

	for b, c := range late {
		contents[b] = c
	}
	answer := keptWhole(kept, read, seen)
	for _, want := range []string{
		"What big.txt held when an earlier update replaced it, in full:\n----- big.txt, as it was -----\n" + long + "----- end of big.txt -----\n",
		"What bin.dat held when an earlier update replaced it is not text (4 bytes). Here it is in base64:\n----- bin.dat, as it was -----\nAAEC/w==\n----- end of bin.dat -----\n",
		"What huge.dat held when an earlier update replaced it is " + strconv.Itoa(len(huge)) + " bytes, too large for AgentBus to show you. It stays saved outside your files.",
		"What lost.txt held when an earlier update replaced it could not be read back just now.",
		// The note could not read these two (CodeRabbit, 2026-11-30: a short
		// text and every link were taken as shown by the note, so the agent
		// never got them).
		"What late.txt held when an earlier update replaced it, in full:\n----- late.txt, as it was -----\nshort, never shown\n",
		`The link late-link pointed at "c.txt" when an earlier update replaced it.`,
	} {
		if !strings.Contains(answer, want) {
			t.Errorf("the next answer lacks %.200q", want)
		}
	}
	// What a note showed whole is not given again.
	if strings.Contains(answer, "a.txt held") || strings.Contains(answer, "The link link") {
		t.Errorf("the next answer repeats what the note showed whole:\n%.400s", answer)
	}
	// What the answer gave whole is not given again.
	if again := keptWhole(kept, read, seen); strings.Contains(again, "late.txt") || strings.Contains(again, "big.txt") {
		t.Errorf("a third answer repeats what was given:\n%.400s", again)
	}
	noGit(t, answer)
}

// An update records a conflict and then fails while it writes; the agent is
// told to call again (review t_70c9460fe2ee1884 P2: the retry finished that
// merge and dropped its answer, found nothing new in the folder, and said
// "Your folder had no changes to take in" while a.txt held conflict markers
// the agent was never told of). The answer for a merge is always its full
// result from its record, whichever call finishes its write.
func TestUpdateRetryTellsWhatTheFinishedMergeDid(t *testing.T) {
	w := newUpdateWorld(t)
	r := w.runner(t, &finishes{}, w.store)
	at := w.attempt(r)
	write(t, filepath.Join(w.space.Dir, "a.txt"), "OURS\nline2\nline3\n")
	write(t, filepath.Join(w.folder, "a.txt"), "FOLDER\nline2\nline3\n")
	write(t, filepath.Join(w.folder, "theirs.txt"), "from the folder\n")
	// The write stops once the merge is recorded.
	undo := isolation.StopWritesForTest(func(p string) error {
		if p == "theirs.txt" {
			return errors.New("stopped")
		}
		return nil
	})
	t.Cleanup(undo)
	at.heardUpdate(&queue.UpdateAsk{Asks: 1})
	at.updateIfAsked()
	notes := at.takeNotes(nil)
	if len(notes) != 1 || !strings.Contains(notes[0].Text, "Call update_files again to try once more.") {
		t.Fatalf("after the failed write the agent was told %+v", notes)
	}
	undo()
	at.heardUpdate(&queue.UpdateAsk{Asks: 2})
	at.updateIfAsked()
	notes = at.takeNotes(nil)
	if len(notes) != 1 {
		t.Fatalf("after the retry: %+v", notes)
	}
	told := notes[0].Text
	for _, want := range []string{
		"An earlier update of your files stopped part way, and AgentBus has finished it.",
		"AgentBus took your folder's changes into your files: 2 files (a.txt, theirs.txt).",
		"between conflict markers (<<<<<<< and >>>>>>>): a.txt. Resolve them, then go on.",
		"Your folder has no changes since then.",
	} {
		if !strings.Contains(told, want) {
			t.Errorf("the retry's note lacks %q:\n%s", want, told)
		}
	}
	if strings.Contains(told, "no changes to take in") {
		t.Errorf("the retry says nothing came in:\n%s", told)
	}
	if got, _ := os.ReadFile(filepath.Join(w.space.Dir, "a.txt")); !strings.Contains(string(got), "<<<<<<< ") {
		t.Fatalf("a.txt = %q, want conflict markers", got)
	}
	noGit(t, told, w.workdir)
}

// The person puts a file where the copy has a folder of ignored files
// (review t_684236f439a9624e P1: the update could not place the file, left
// the folder, and recorded the merge as written; the turn's end then had no
// file there, which read as the agent's removal, and an apply removed the
// person's new file). Every path the write leaves is on the turn's end with
// what it held, and Apply refuses it by its marker check while the copy
// still holds that. Once the agent has changed the path, the same apply
// writes it.
func TestApplyRefusesWhatATurnsUpdateLeft(t *testing.T) {
	for _, resolved := range []bool{false, true} {
		name := "left as it was"
		if resolved {
			name = "changed by the agent"
		}
		t.Run(name, func(t *testing.T) {
			w := newUpdateWorldWith(t, func(folder string) {
				write(t, filepath.Join(folder, ".gitignore"), "cache/\n")
			})
			control := &finishes{}
			r := w.runner(t, control, w.store)
			at := w.attempt(r)
			write(t, filepath.Join(w.space.Dir, "mine.txt"), "mine\n")
			if err := os.MkdirAll(filepath.Join(w.space.Dir, "cache"), 0o755); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(w.space.Dir, "cache", "output.tmp"), "tmp\n")
			write(t, filepath.Join(w.folder, "cache"), "the person's file\n")
			at.heardUpdate(&queue.UpdateAsk{Asks: 1})
			at.updateIfAsked()
			notes := at.takeNotes(nil)
			if len(notes) != 1 || !strings.Contains(notes[0].Text, "cache") ||
				!strings.Contains(notes[0].Text, "The person cannot apply one of them until you have changed it.") {
				t.Fatalf("the agent was told %+v", notes)
			}
			noGit(t, notes[0].Text, w.workdir)
			if resolved {
				if err := os.RemoveAll(filepath.Join(w.space.Dir, "cache")); err != nil {
					t.Fatal(err)
				}
				write(t, filepath.Join(w.space.Dir, "cache"), "the agent's\n")
			}
			at.finish(context.Background(), queue.Finish{Status: queue.Finished, Session: "s1", Result: []byte(`{"state":"finished"}`)})
			_, res := control.only(t)
			if len(res.Updates) != 1 || !slices.Equal(res.Updates[0].Left, []queue.LeftFile{{Path: "cache"}}) ||
				!slices.Equal(res.Updates[0].Unresolved, []string{"cache"}) {
				t.Fatalf("the end's updates: %+v, want cache left, holding no file", res.Updates)
			}
			u := res.Updates[0]
			c := &connector.Connector{Folders: w.reg, Store: w.store}
			places := []workspace.Place{{Ref: w.spec.FolderRef}}
			_, err := c.ApplyPlaces(context.Background(), places, u.From, res.Changeset, true, u.Left...)
			var cf *connector.Conflict
			if resolved {
				if err != nil {
					t.Fatalf("apply once the agent changed cache: %v", err)
				}
				if got, _ := os.ReadFile(filepath.Join(w.folder, "cache")); string(got) != "the agent's\n" {
					t.Fatalf("the folder's cache = %q", got)
				}
				return
			}
			if !errors.As(err, &cf) || len(cf.Files) != 1 || cf.Files[0].Path != "cache" || cf.Files[0].Why != connector.WhyLeft {
				t.Fatalf("apply: %v, want cache refused: %q", err, connector.WhyLeft)
			}
			if got, _ := os.ReadFile(filepath.Join(w.folder, "cache")); string(got) != "the person's file\n" {
				t.Fatalf("the folder's cache = %q, want the person's file still there", got)
			}
			if _, err := os.Lstat(filepath.Join(w.folder, "mine.txt")); !os.IsNotExist(err) {
				t.Fatalf("a refused apply wrote mine.txt (%v)", err)
			}
		})
	}
}

// An agent that calls update_files without having had a note is answered
// at its next model call (review t_684236f439a9624e P2: the runner asked
// control at a call only once a note had been given, so that call merged
// nothing and the agent went on with stale files). The runner asks control
// at every main-thread call of a turn in a copy.
func TestUpdateAskedWithoutANoteIsMadeAtTheNextCall(t *testing.T) {
	w := newUpdateWorld(t)
	control := &finishes{}
	r := w.runner(t, control, w.store)
	at := w.attempt(r)
	write(t, filepath.Join(w.folder, "theirs.txt"), "from the folder\n")
	at.updateIfAsked() // a call before any ask: nothing
	if notes := at.takeNotes(nil); len(notes) != 0 {
		t.Fatalf("before any ask: %+v", notes)
	}
	// The agent calls the tool: control holds the ask, and no heartbeat
	// comes before the next model call.
	control.mu.Lock()
	control.asks = 1
	control.mu.Unlock()
	at.updateIfAsked()
	notes := at.takeNotes(nil)
	if len(notes) != 1 || !strings.Contains(notes[0].Text, "AgentBus took your folder's changes into your files: 1 file (theirs.txt).") {
		t.Fatalf("at the next call the agent was told %+v", notes)
	}
	if got, _ := os.ReadFile(filepath.Join(w.space.Dir, "theirs.txt")); string(got) != "from the folder\n" {
		t.Fatalf("theirs.txt = %q", got)
	}
	at.updateIfAsked() // the same ask is not made twice
	if notes := at.takeNotes(nil); len(notes) != 0 {
		t.Fatalf("the ask was answered again: %+v", notes)
	}
}

// An ask still open when the agent ends is made before the end checkpoint:
// the turn's end carries the merge, and its own changes do not hold the
// folder's file.
func TestUpdateAskedAndNeverCalledAgainIsMadeAtTheEnd(t *testing.T) {
	w := newUpdateWorld(t)
	control := &finishes{asks: 1}
	r := w.runner(t, control, w.store)
	at := w.attempt(r)
	write(t, filepath.Join(w.space.Dir, "mine.txt"), "mine\n")
	write(t, filepath.Join(w.folder, "theirs.txt"), "from the folder\n")
	at.finish(context.Background(), queue.Finish{Status: queue.Finished, Session: "s1", Result: []byte(`{"state":"finished"}`)})
	_, res := control.only(t)
	if len(res.Updates) != 1 || res.Updates[0].From == "" {
		t.Fatalf("the end carries %+v, want the merge", res.Updates)
	}
	if got, _ := os.ReadFile(filepath.Join(w.space.Dir, "theirs.txt")); string(got) != "from the folder\n" {
		t.Fatalf("theirs.txt = %q", got)
	}
	var own []string
	for _, f := range res.Changes.Files {
		own = append(own, f.Path)
	}
	if !slices.Equal(own, []string{"mine.txt"}) {
		t.Fatalf("the turn's own changes: %v", own)
	}
}

// A turn's updates ride on its finish before its changes are fitted, so
// past their share of the body the turn ends failed and says why, and the
// finish still fits the runner protocol's limit (CodeRabbit, 2026-11-30:
// nothing bounded them, so many updates, or one that left many paths, made
// a finish control refused for its size). The share is made small here.
func TestTurnUpdatesPastTheirShareEndTheTurnFailed(t *testing.T) {
	old := maxUpdatesBody
	maxUpdatesBody = 64
	t.Cleanup(func() { maxUpdatesBody = old })
	w := newUpdateWorld(t)
	control := &finishes{}
	r := w.runner(t, control, w.store)
	at := w.attempt(r)
	w.updated(t, at)
	at.finish(context.Background(), queue.Finish{Status: queue.Finished, Session: "s1", Result: []byte(`{"state":"finished"}`)})
	call, res := control.only(t)
	if call.Status != queue.Failed || call.Reason != ReasonChangesNotKept || len(res.Updates) != 0 ||
		!strings.Contains(res.Error, "the folder's changes it took in name too many files to report") {
		t.Fatalf("the finish: %s %s %+v %q", call.Status, call.Reason, res.Updates, res.Error)
	}
	if b, _ := json.Marshal(call); len(b) > jobs.MaxBody {
		t.Fatalf("the finish is %d bytes", len(b))
	}
}

// A copy that can never take an update (no private git, an overlay, a git
// worktree) answers the agent in plain words, as Update between turns does,
// and never asks it to call again (review round 2026-11-30, P2: it was told
// to call update_files again, which can never work there).
func TestUpdateNeverPossibleSaysSo(t *testing.T) {
	w := newUpdateWorld(t)
	w.space.Shadow = false
	t.Cleanup(func() { w.space.Shadow = true })
	r := w.runner(t, &finishes{}, w.store)
	at := w.attempt(r)
	write(t, filepath.Join(w.folder, "theirs.txt"), "from the folder\n")
	at.heardUpdate(&queue.UpdateAsk{Asks: 1})
	at.updateIfAsked()
	notes := at.takeNotes(nil)
	if len(notes) != 1 {
		t.Fatalf("notes: %+v", notes)
	}
	text := notes[0].Text
	if strings.Contains(text, "to try once more") || !strings.Contains(text, "cannot take in your folder's changes") ||
		!strings.Contains(text, "will not change that") {
		t.Fatalf("the agent was told %q", text)
	}
}

// A merge that has a conflict markers cannot show takes nothing in. Its
// answer names only those files as ones markers cannot show; the other
// conflicting files, which markers could show, are named as held back with
// them (gap audit 2026-12-09, N6: twelve files were all said to be ones
// markers cannot show).
func TestUpdateNamesOnlyTheFilesMarkersCannotShow(t *testing.T) {
	w := newUpdateWorldWith(t, func(folder string) {
		write(t, filepath.Join(folder, "b.txt"), "b1\nb2\n")
	})
	r := w.runner(t, &finishes{}, w.store)
	at := w.attempt(r)
	write(t, filepath.Join(w.space.Dir, "a.txt"), "OURS\nline2\nline3\n")
	write(t, filepath.Join(w.folder, "a.txt"), "FOLDER\nline2\nline3\n")
	write(t, filepath.Join(w.space.Dir, "b.txt"), "b1 changed\nb2\n")
	if err := os.Remove(filepath.Join(w.folder, "b.txt")); err != nil {
		t.Fatal(err)
	}
	at.heardUpdate(&queue.UpdateAsk{Asks: 1})
	at.updateIfAsked()
	notes := at.takeNotes(nil)
	if len(notes) != 1 {
		t.Fatalf("notes after the update: %+v", notes)
	}
	told := notes[0].Text
	for _, want := range []string{
		"Nothing was taken in: b.txt changed both in your files and in the folder, in a way conflict markers cannot show",
		"Other files changed on both sides were held back with it: a.txt.",
		"Your files are as you left them.",
	} {
		if !strings.Contains(told, want) {
			t.Errorf("the note lacks %q:\n%s", want, told)
		}
	}
	if strings.Contains(told, "a.txt, b.txt changed") || strings.Contains(told, "a.txt changed both") {
		t.Errorf("a.txt, which markers can show, is named as one they cannot:\n%s", told)
	}
	if got, _ := os.ReadFile(filepath.Join(w.space.Dir, "a.txt")); string(got) != "OURS\nline2\nline3\n" {
		t.Fatalf("a.txt = %q, want the copy's own", got)
	}
	noGit(t, told, w.workdir)
}
