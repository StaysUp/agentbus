//go:build integration

package run

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// Every walled turn is told where its scratch files go, in its
// instructions; a Direct turn is not.
func TestWalledTurnIsToldWhereScratchGoes(t *testing.T) {
	for _, copy := range []bool{true, false} {
		folder := realTemp(t)
		t.Setenv("HOME", realTemp(t))
		path := filepath.Join(t.TempDir(), settings.PolicyFile)
		writePerm(t, path, "")
		st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		data := realTemp(t)
		e, err := New(Config{TurnTempRoot: testTurnTempRoot(t), TurnTempOwner: "test", Store: st, BaseURL: "http://127.0.0.1:1", ToolsFiles: t.TempDir(), Settings: settings.NewFiles(filepath.Dir(path)),
			Wire: func(string, string, Access) (Launch, error) {
				return Launch{Path: "/bin/sh", Args: []string{"-c", "exit 0"}}, nil
			},
			Wall:        func(w Wall, argv []string) ([]string, string, error) { return argv, "s", os.Mkdir(w.Dir, 0o700) },
			WallFolders: func() ([]string, []string) { return []string{realTemp(t)}, []string{data} }, WallFiles: filepath.Join(data, "walls")})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(e.StopAll)
		turn, err := e.Start(Request{Harness: "claude", Folder: folder, Copy: copy, Temp: realTemp(t), Prompt: "hi"})
		if err != nil {
			t.Fatalf("copy %v: Start: %v", copy, err)
		}
		turn.Ended()
		recs, err := st.After(0, store.Filter{Turn: turn.ID}, 100)
		if err != nil {
			t.Fatal(err)
		}
		// The record holds the line as JSON, its quotes escaped.
		line, _ := json.Marshal(WallScratchLine)
		told := false
		for _, r := range recs {
			told = told || (r.Kind == event.ContextAdded && strings.Contains(string(r.Data), strings.Trim(string(line), `"`)))
		}
		if told != copy {
			t.Errorf("copy %v: told where scratch goes %v", copy, told)
		}
	}
}

// wallRefusedRecorded runs one Copy turn whose wall reports list and
// incomplete, and answers its wall.refused, checked to be read from the
// turn's own wall folder and recorded before its run.ended.
func wallRefusedRecorded(t *testing.T, list []WallRefusal, incomplete bool) []event.Event {
	t.Helper()
	t.Setenv("HOME", realTemp(t))
	path := filepath.Join(t.TempDir(), settings.PolicyFile)
	writePerm(t, path, "")
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	data := realTemp(t)
	var wallDir, askedDir string
	e, err := New(Config{TurnTempRoot: testTurnTempRoot(t), TurnTempOwner: "test", Store: st, BaseURL: "http://127.0.0.1:1", ToolsFiles: t.TempDir(), Settings: settings.NewFiles(filepath.Dir(path)),
		Wire: func(string, string, Access) (Launch, error) {
			return Launch{Path: "/bin/sh", Args: []string{"-c", "exit 0"}}, nil
		},
		Wall: func(w Wall, argv []string) ([]string, string, error) {
			wallDir = w.Dir
			return argv, "s", os.Mkdir(w.Dir, 0o700)
		},
		WallRefused: func(dir string) ([]WallRefusal, bool) {
			askedDir = dir
			return list, incomplete
		},
		WallFolders: func() ([]string, []string) { return []string{realTemp(t)}, []string{data} }, WallFiles: filepath.Join(data, "walls")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.StopAll)
	turn, err := e.Start(Request{Harness: "claude", Folder: realTemp(t), Copy: true, Temp: realTemp(t), Prompt: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	turn.Ended()
	if askedDir == "" || askedDir != wallDir {
		t.Fatalf("the refusals were read from %q, want the wall's own folder %q", askedDir, wallDir)
	}
	recs, err := st.After(0, store.Filter{Turn: turn.ID}, 100)
	if err != nil {
		t.Fatal(err)
	}
	var refused []event.Event
	ended := false
	for _, r := range recs {
		switch r.Kind {
		case event.WallRefused:
			if ended {
				t.Error("a wall.refused after the run.ended")
			}
			var ev event.Event
			if err := json.Unmarshal(r.Data, &ev); err != nil {
				t.Fatal(err)
			}
			refused = append(refused, ev)
		case event.RunEnded:
			ended = true
		}
	}
	return refused
}

// The writes a turn's wall refused are recorded once its command ends,
// before its run.ended: one wall.refused each, from its own wall's folder,
// a /tmp one told where scratch goes, the last saying how many more there
// were.
func TestWallRefusedWritesAreRecorded(t *testing.T) {
	list := []WallRefusal{
		{Path: "/private/tmp/x", Operation: "file-write-create", Process: "bash"},
		{Path: "/private/var/folders/x8/abc123/T/tmp.Qz81Lm", Operation: "file-write-create", Process: "mktemp"},
	}
	for i := range RefusalsKept - 2 {
		list = append(list, WallRefusal{Path: fmt.Sprintf("/Users/me/f%d", i), Operation: "file-write-data", Process: "node", Count: 1})
	}
	list = append(list, WallRefusal{Path: "/Users/me/past", Operation: "file-write-data", Process: "node", Count: 3})
	refused := wallRefusedRecorded(t, list, false)
	if len(refused) != RefusalsKept {
		t.Fatalf("wall.refused %+v, want %d", refused, RefusalsKept)
	}
	if r := refused[0]; *r.Refused != (event.WallRefusal{Path: "/private/tmp/x", Operation: "file-write-create", Process: "bash"}) || !strings.Contains(r.Text, "$TMPDIR") {
		t.Errorf("the /tmp refusal: %+v %q", r.Refused, r.Text)
	}
	if r := refused[1]; !strings.Contains(r.Text, "$TMPDIR") || !strings.Contains(r.Text, "mktemp") {
		t.Errorf("the system temp folder's refusal: %+v %q, want $TMPDIR and mktemp named", r.Refused, r.Text)
	}
	if r := refused[len(refused)-1]; r.Refused.More != 3 || r.Refused.Incomplete || r.Refused.Path != fmt.Sprintf("/Users/me/f%d", RefusalsKept-3) || strings.Contains(r.Text, "/tmp") {
		t.Errorf("the last refusal: %+v %q, want more 3 (the count of the one past the limit)", r.Refused, r.Text)
	}
}

// A wall that could not read all of a turn's refused writes from the log
// says so on the record, never silently: on the last wall.refused, or, with
// none read, on one wall.refused of its own with no path and fixed words. A
// complete report with none read records nothing.
func TestWallRefusedIncompleteIsRecorded(t *testing.T) {
	one := []WallRefusal{{Path: "/Users/me/f", Operation: "file-write-data", Process: "node"}}
	t.Run("with refusals", func(t *testing.T) {
		refused := wallRefusedRecorded(t, append(one, WallRefusal{Path: "/Users/me/g", Operation: "file-write-data", Process: "node"}), true)
		if len(refused) != 2 || refused[0].Refused.Incomplete || !refused[1].Refused.Incomplete {
			t.Fatalf("wall.refused %+v, want 2 and only the last incomplete", refused)
		}
	})
	t.Run("none read", func(t *testing.T) {
		refused := wallRefusedRecorded(t, nil, true)
		if len(refused) != 1 || *refused[0].Refused != (event.WallRefusal{Incomplete: true}) || refused[0].Text != incompleteText {
			t.Fatalf("wall.refused %+v, want one incomplete with no path", refused)
		}
	})
	t.Run("none, complete", func(t *testing.T) {
		if refused := wallRefusedRecorded(t, nil, false); len(refused) != 0 {
			t.Fatalf("wall.refused %+v, want none", refused)
		}
	})
}

// agy's resume is in the home its last run ran in. A walled agy turn after
// a run in the session's home resumes it; one after a run elsewhere (a
// session from before agy ran in the session's home, or a Direct turn) gets
// the earlier turns as text, never a --conversation its home does not hold
// (found in review 2026-12-07, t_f7c527f2da15b3d4). A Direct turn after a
// walled run does the same the other way.
func TestAgyResumesOnlyFromTheHomeItRanIn(t *testing.T) {
	cases := []struct {
		name               string
		lastInSessionHome  bool
		nowCopy, wantResum bool
	}{
		{"walled after walled", true, true, true},
		{"walled after a run in the person's home", false, true, false},
		{"direct after walled", true, false, false},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got Wall
			e, _, _ := wallHomeEngine(t, &got, nil)
			lastArgv = nil
			session, folder := fmt.Sprintf("s%07d", i+1), realTemp(t)
			for _, ev := range []event.Event{
				{ID: "e1", Kind: event.TurnStarted, Session: session, Turn: "t_first", Harness: "agy", Folder: folder, Text: "first"},
				{ID: "e2", Kind: event.RunStarted, Session: session, Turn: "t_first", Hold: "hold_1", Harness: "agy", Folder: folder, OwnLogin: true, SessionHome: c.lastInSessionHome},
				{ID: "e3", Kind: event.RunEnded, Session: session, Turn: "t_first", Hold: "hold_1", Harness: "agy", Folder: folder, ResumeID: "conv-1"},
			} {
				if _, _, err := e.cfg.Store.Append(ev); err != nil {
					t.Fatal(err)
				}
			}
			req := Request{Harness: "agy", Folder: folder, Session: session, Made: true, Prompt: "next", OwnLogin: true}
			if c.nowCopy {
				req.Copy, req.Temp = true, realTemp(t)
			}
			turn, err := e.Start(req)
			argv := lastArgv
			if !c.nowCopy {
				if err != nil {
					t.Fatalf("the Direct turn did not start: %v", err)
				}
				<-turn.Done()
				_, _, transcript, found, err := e.cfg.Store.TurnStart(session, turn.ID)
				if err != nil || !found {
					t.Fatalf("no turn.started: %v", err)
				}
				if transcript == c.wantResum {
					t.Fatalf("as text %v, want resume %v", transcript, c.wantResum)
				}
				return
			}
			if got.Level == "" {
				t.Fatalf("no wall was built: %v", err)
			}
			if resumed := slices.Contains(argv, "--conversation"); resumed != c.wantResum {
				t.Fatalf("--conversation in %q is %v, want %v", argv, resumed, c.wantResum)
			}
		})
	}
}

// Round 4 (2026-12-21): a codex turn of an agent whose home is its own, on
// the person's login, runs in a CODEX_HOME of its own for the turn
// (borrowsLogin), where no vendor resume is: after a run in the agent's
// home that left one, it gets the earlier turns as text, never a resume its
// folder does not hold. The same turn on the home's own login resumes.
func TestCodexBorrowedLoginNeverResumes(t *testing.T) {
	for i, c := range []struct {
		name       string
		homeLogin  bool
		wantResume bool
	}{{"person's login", false, false}, {"home's own login", true, true}} {
		t.Run(c.name, func(t *testing.T) {
			var got Wall
			e, home, _ := wallHomeEngine(t, &got, nil)
			e.cfg.AgentHomes = filepath.Join(realTemp(t), "agents")
			if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(home, ".codex", "auth.json"), []byte("PERSON"), 0o600); err != nil {
				t.Fatal(err)
			}
			const agent = ids.AgentID("a_0123456789abcdef")
			lastArgv = nil
			session, folder := fmt.Sprintf("s%07d", i+11), realTemp(t)
			for _, ev := range []event.Event{
				{ID: "e1", Kind: event.TurnStarted, Session: session, Turn: "t_first", Harness: "codex", Folder: folder, Text: "first", AgentID: agent},
				{ID: "e2", Kind: event.RunStarted, Session: session, Turn: "t_first", Hold: "hold_1", Harness: "codex", Folder: folder, OwnLogin: true, AgentHome: agent, AgentID: agent},
				{ID: "e3", Kind: event.RunEnded, Session: session, Turn: "t_first", Hold: "hold_1", Harness: "codex", Folder: folder, ResumeID: "thread-1"},
			} {
				if _, _, err := e.cfg.Store.Append(ev); err != nil {
					t.Fatal(err)
				}
			}
			req := Request{Harness: "codex", Folder: folder, Session: session, Made: true, Prompt: "next", OwnLogin: true,
				AgentHome: true, AgentID: agent, HomeLogin: c.homeLogin, Copy: true, Temp: realTemp(t)}
			_, err := e.Start(req)
			if got.Level == "" {
				t.Fatalf("no wall was built: %v", err)
			}
			if resumed := slices.Contains(lastArgv, "thread-1"); resumed != c.wantResume {
				t.Fatalf("the resume in %q is %v, want %v", lastArgv, resumed, c.wantResume)
			}
			if _, err := os.Lstat(filepath.Join(e.cfg.AgentHomes, string(agent), ".codex", "auth.json")); err == nil {
				t.Error("the agent's home holds an auth.json")
			}
		})
	}
}

// Finding 4 (2026-12-22): the first turn of a new agy home, sent on the
// home's login (control has no row for it yet), is refused with the line
// that signs it in, and agy is never started: no wall is built, so no
// command runs. The tool's folder is made, so the runner's probe reports
// the home. A home that holds agy's login file starts as before.
func TestNewAgyHomeFirstTurnRefusedWithTheLine(t *testing.T) {
	for i, signedIn := range []bool{false, true} {
		var got Wall
		e, _, _ := wallHomeEngine(t, &got, nil)
		e.cfg.AgentHomes = filepath.Join(realTemp(t), "agents")
		const agent = ids.AgentID("a_0123456789abcdef")
		home := filepath.Join(e.cfg.AgentHomes, string(agent))
		agy, _ := harness.Get("agy")
		if signedIn {
			if _, why := e.homes().Make(agent); why != "" {
				t.Fatal(why)
			}
			f := filepath.Join(home, agy.Info().HomeLogin.Files[0])
			if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f, []byte("AGENT"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		lastArgv = nil
		_, err := e.Start(Request{Harness: "agy", Folder: realTemp(t), NewSession: fmt.Sprintf("s%07d", i+31), Prompt: "hi", OwnLogin: true,
			AgentHome: true, AgentID: agent, HomeLogin: true, Copy: true, Temp: realTemp(t)})
		if signedIn {
			if got.Level == "" {
				t.Errorf("a signed-in agy home did not start: %v", err)
			}
			continue
		}
		line := harness.HomeLoginLine(agy.Info(), home)
		if err == nil || !strings.Contains(err.Error(), line) || got.Level != "" || lastArgv != nil {
			t.Fatalf("a new agy home's first turn: %v, wall %q, argv %q; want refused with %s", err, got.Level, lastArgv, line)
		}
		if fi, err := os.Stat(filepath.Join(home, agy.Info().ConfigDir)); err != nil || !fi.IsDir() {
			t.Errorf("agy's folder in the new home: %v", err)
		}
	}
}

// Finding 5 (2026-12-22), the macOS shape of DESIGN_login_folders 6a (agy
// 1.6.1, macOS 13.0.1, 2026-12-19): with HOME at an agent's home, agy finds
// no login Keychain and keeps its login in a file there. So a turn on that
// home's login starts though the Keychain check finds no item from the
// home (it checks the person's login, not the home's), and the home gets no
// Keychains link. A turn on the person's login from such a home would still
// be checked. Not a live check: that is his, on the Mac.
func TestAgyHomeLoginNeedsNoKeychain(t *testing.T) {
	var got Wall
	e, _, _ := wallHomeEngine(t, &got, nil)
	e.cfg.AgentHomes = filepath.Join(realTemp(t), "agents")
	asked := false
	e.cfg.KeychainHas = func(string, string) (bool, bool) { asked = true; return false, true }
	const agent = ids.AgentID("a_0123456789abcdef")
	home, why := e.homes().Make(agent)
	if why != "" {
		t.Fatal(why)
	}
	agy, _ := harness.Get("agy")
	f := filepath.Join(home, agy.Info().HomeLogin.Files[0])
	if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte("AGENT"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := e.Start(Request{Harness: "agy", Folder: realTemp(t), NewSession: "s0000041", Prompt: "hi", OwnLogin: true,
		AgentHome: true, AgentID: agent, HomeLogin: true, Copy: true, Temp: realTemp(t)})
	if got.Level == "" {
		t.Fatalf("agy on its home's file login did not start: %v (Keychain asked %v)", err, asked)
	}
	if _, err := os.Lstat(filepath.Join(home, "Library", "Keychains")); err == nil {
		t.Error("the agent's home got a Keychains link")
	}
}
