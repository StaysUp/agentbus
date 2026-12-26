//go:build integration

package run

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/store"
)

// replacedHistory is control's record saying the session's copy was removed
// since its last turn, or not.
type replacedHistory struct {
	History
	replaced bool
	reset    bool
	resume   bool // the vendor's own resume can carry on
}

func (h *replacedHistory) Continuation(session string) (store.Continuation, error) {
	c, err := h.History.Continuation(session)
	if h.resume {
		c.ResumeID, c.RanSinceResume, c.ResumeStale, c.ResumeSessionHome = "5f0c1c1e-0000-4000-8000-000000000001", false, false, true
	}
	c.CopyReplaced, c.CopyReset = h.replaced, h.reset
	return c, err
}

// A turn is told its copy is a new one, or was reset by a discard, or both in
// one text, when the record says so and it runs in a copy, once: as a note for a harness own replay serves, and before the
// prompt for agy, which takes neither a note nor instructions, whether its
// conversation goes on by its own resume or as text. A turn in the
// same copy, a turn in the person's folder and a session's first turn are told
// nothing.
func TestNewCopyIsToldOnce(t *testing.T) {
	const isNew, wasReset, both = "Your working folder is a new copy", "Your working folder was reset", "The new copy was then reset too"
	for _, c := range []struct {
		name, harness  string
		copy, replaced bool
		reset          bool
		ofWork, resume bool
		noted, before  bool // told by a note, or before the prompt
	}{
		{name: "a new copy", harness: "claude", copy: true, replaced: true, noted: true},
		{name: "a new copy of another workspace's work", harness: "claude", copy: true, replaced: true, ofWork: true, noted: true},
		{name: "a new copy, codex", harness: "codex", copy: true, replaced: true, noted: true},
		{name: "a new copy, the earlier turns as text", harness: "agy", copy: true, replaced: true, before: true},
		{name: "a new copy, the vendor's resume", harness: "agy", copy: true, replaced: true, resume: true, before: true},
		{name: "a reset copy", harness: "claude", copy: true, reset: true, noted: true},
		{name: "a reset copy, codex", harness: "codex", copy: true, reset: true, noted: true},
		{name: "a reset copy, the earlier turns as text", harness: "agy", copy: true, reset: true, before: true},
		{name: "a reset copy, the vendor's resume", harness: "agy", copy: true, reset: true, resume: true, before: true},
		{name: "a new copy, reset too", harness: "claude", copy: true, replaced: true, reset: true, noted: true},
		{name: "the same copy", harness: "claude", copy: true},
		{name: "the same copy, no notes", harness: "agy", copy: true},
		{name: "a direct session", harness: "claude", replaced: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			said := isNew
			if !c.replaced && c.reset {
				said = wasReset
			}
			d := t.TempDir()
			var walls []Wall
			e, _ := toolsEngine(t, d, &walls)
			var earlier string
			e.cfg.ReplayBase = func(string, string) (ReplayPlan, error) { return ReplayPlan{Turn: earlier}, nil }
			h := &replacedHistory{History: e.cfg.Store}
			e.cfg.History = h
			var notes []string
			req := Request{Harness: c.harness, Prompt: "hi", Token: testTurnKey, APIURL: testAPIURL, Copy: c.copy, CopyOfWork: c.ofWork,
				Made: true, Note: func(text string) { notes = append(notes, text) }}
			run := func(req Request) *Turn {
				t.Helper()
				if c.copy {
					req.Temp = realDir(t)
				}
				turn, err := e.Start(req)
				if err != nil {
					t.Fatal(err)
				}
				<-turn.Done()
				return turn
			}
			first := req
			first.Folder = realDir(t)
			one := run(first)
			if len(notes) != 0 {
				t.Fatalf("the first turn's notes: %q", notes)
			}
			earlier, h.replaced, h.reset, h.resume = one.ID, c.replaced, c.reset, c.resume
			next := req
			next.Session = one.Session
			run(next)

			if got := len(notes) == 1 && strings.HasPrefix(notes[0], contextText(said)); got != c.noted || !c.noted && len(notes) != 0 {
				t.Errorf("notes %q, want it told: %v", notes, c.noted)
			}
			if c.noted && len(notes) == 1 && strings.Contains(notes[0], "the work this session first started from") != c.ofWork {
				t.Errorf("the note names the wrong source: %q", notes[0])
			}
			if c.noted && len(notes) == 1 && strings.Contains(notes[0], both) != (c.replaced && c.reset) {
				t.Errorf("the note on a copy replaced %v, reset %v: %q", c.replaced, c.reset, notes[0])
			}
			args, err := os.ReadFile(filepath.Join(d, "args"))
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			if c.before {
				n = 1
			}
			if got := strings.Count(string(args), said); got != n {
				t.Errorf("in the agent's arguments %d times, want %d:\n%s", got, n, args)
			}
			// Ahead of the person's message it is no notice: that would hold
			// the person's words too.
			if c.before && strings.Contains(string(args), contextText(said)) {
				t.Errorf("told before the prompt as a notice:\n%s", args)
			}
			if c.before && strings.Contains(string(args), "in your current folder") {
				t.Errorf("the agent is told its files are still there:\n%s", args)
			}
			evs, err := e.cfg.Store.After(0, store.Filter{Kinds: []string{string(event.TurnStarted)}, Session: one.Session, Only: true}, 10)
			if err != nil || len(evs) != 2 {
				t.Fatalf("%d turns started: %v", len(evs), err)
			}
			for i, rec := range evs {
				var ev event.Event
				if err := json.Unmarshal(rec.Data, &ev); err != nil {
					t.Fatal(err)
				}
				if got, want := strings.Contains(ev.Context, said), c.before && i == 1; got != want {
					t.Errorf("turn %d's record says it was told before its prompt: %v, want %v", i+1, got, want)
				}
				if want := "resume"; i == 1 && c.resume && ev.Continuity != want {
					t.Errorf("the turn continues by %q, want %q", ev.Continuity, want)
				}
			}
		})
	}
}

// A session that ran only a command so far has its first agent turn start as
// a first turn does. Its text of that command says the copy is a new one when
// the command's copy was removed, from the record alone, and that the files
// are in the folder when it was not.
func TestFirstAgentTurnAfterACommandInARemovedCopy(t *testing.T) {
	const ws, session = "ws_00000000000000aa", "s0000001"
	for name, closed := range map[string]bool{"the copy was removed": true, "the same copy": false} {
		t.Run(name, func(t *testing.T) {
			d := t.TempDir()
			var walls []Wall
			e, _ := toolsEngine(t, d, &walls)
			e.cfg.ReplayBase = func(string, string) (ReplayPlan, error) { return ReplayPlan{}, nil }
			code := 0
			evs := []event.Event{
				{ID: "e1", Kind: event.TurnStarted, Session: session, Turn: "t_sh", Workspace: ws, Harness: "shell", Text: "echo x > out.txt", Continuity: ByNone},
				{ID: "e2", Kind: event.RunStarted, Session: session, Turn: "t_sh", Hold: "h1", Harness: "shell"},
				{ID: "e3", Kind: event.RunEnded, Session: session, Turn: "t_sh", Hold: "h1", ExitCode: &code},
			}
			if closed {
				evs = append(evs, event.Event{ID: "e4", Kind: event.WorkspaceClosed, Workspace: ws})
			}
			for _, ev := range evs {
				if _, _, err := e.cfg.Store.Append(ev); err != nil {
					t.Fatal(err)
				}
			}
			var notes []string
			turn, err := e.Start(Request{Harness: "claude", NewSession: session, Workspace: ws, Folder: realDir(t), Copy: true, Temp: realDir(t),
				Prompt: "what is in out.txt?", Token: testTurnKey, APIURL: testAPIURL, Note: func(text string) { notes = append(notes, text) }})
			if err != nil {
				t.Fatal(err)
			}
			<-turn.Done()
			recs, err := e.cfg.Store.After(0, store.Filter{Kinds: []string{string(event.TurnStarted)}, Session: session, Only: true}, 10)
			if err != nil || len(recs) != 2 {
				t.Fatalf("%d turns started: %v", len(recs), err)
			}
			var started event.Event
			if err := json.Unmarshal(recs[1].Data, &started); err != nil {
				t.Fatal(err)
			}
			got := started.Context
			if !strings.Contains(got, "echo x > out.txt") {
				t.Fatalf("the turn is not shown the command:\n%s", got)
			}
			if strings.Contains(got, newCopyLine(false, false)) != closed || strings.Contains(got, filesHere) == closed {
				t.Errorf("the turn's text of the command, its copy removed %v:\n%s", closed, got)
			}
			if len(notes) != 0 {
				t.Errorf("told a second time, by notes %q", notes)
			}
		})
	}
}
