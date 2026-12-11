package run

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// wallHomeEngine is the personal runner (agentbus up) with homes for the
// sessions that need one, whose wall stops each turn once it is built and
// keeps it in got, after inspect (when set) has looked at it while the turn's
// folders are still there.
func wallHomeEngine(t *testing.T, got *Wall, inspect func(Wall)) (e *Engine, home, homes string) {
	t.Helper()
	home, data, copies := realTemp(t), realTemp(t), realTemp(t)
	t.Setenv("HOME", home)
	homes = filepath.Join(copies, ".homes")
	path := filepath.Join(t.TempDir(), settings.PolicyFile)
	writePerm(t, path, "")
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e, err = New(Config{Store: st, BaseURL: "http://127.0.0.1:1", Settings: settings.NewFiles(filepath.Dir(path)),
		Personal: true, Homes: homes, HomesMade: filepath.Join(data, "homes-made"),
		Wire: func(string, string, Access) (Launch, error) {
			return Launch{Path: "/bin/sh", Env: os.Environ()}, nil
		},
		Wall: func(w Wall, argv []string) ([]string, string, error) {
			*got = w
			lastArgv = argv
			if inspect != nil {
				inspect(w)
			}
			return nil, "", errWallSeen
		},
		WallFolders: func() ([]string, string) { return []string{copies}, data },
		WallFiles:   filepath.Join(data, "walls"), Logf: func(string, ...any) {}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.StopAll)
	return e, home, homes
}

// lastArgv is the command wallHomeEngine's wall was last handed.
var lastArgv []string

func realTemp(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// agy runs in the session's own home in a wall, on its own login too: its
// HOME is that home, the wall keeps it whole, and the person's login file is
// linked into it, never copied, so the person's file stays the one copy and
// the wall refuses a write through the link (the person's home is on no
// list). claude, on its own login, runs in the person's home, which the wall
// never keeps.
func TestAgyRunsInTheSessionsHomeInAWall(t *testing.T) {
	var got Wall
	var linkedTo string
	var linkErr error
	e, home, homes := wallHomeEngine(t, &got, func(w Wall) {
		linkedTo, linkErr = os.Readlink(filepath.Join(w.Home, ".gemini/antigravity-cli/antigravity-oauth-token"))
	})
	login := filepath.Join(home, ".gemini/antigravity-cli/antigravity-oauth-token")
	if err := os.MkdirAll(filepath.Dir(login), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(login, []byte("token"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := e.Start(Request{Harness: "agy", Folder: realTemp(t), Copy: true, Temp: realTemp(t), Prompt: "hi", OwnLogin: true})
	if err == nil || got.Level == "" {
		t.Fatalf("no wall was built: %v", err)
	}
	sessionHome := got.Home
	if filepath.Dir(sessionHome) != homes || !slices.Contains(got.Keep, sessionHome) || slices.Contains(got.Keep, home) {
		t.Fatalf("agy's wall: HOME %s, keep %v; want the session's home in %s kept, the person's home not", sessionHome, got.Keep, homes)
	}
	if linkErr != nil || linkedTo != login {
		t.Fatalf("the login in the session's home: %q %v, want a link to %s", linkedTo, linkErr, login)
	}
	if b, err := os.ReadFile(login); err != nil || string(b) != "token" {
		t.Fatalf("the person's login file changed: %q %v", b, err)
	}

	// claude on its own login: the person's home, never kept.
	got = Wall{}
	_, err = e.Start(Request{Harness: "claude", Folder: realTemp(t), Copy: true, Temp: realTemp(t), Prompt: "hi", OwnLogin: true})
	if err == nil || got.Level == "" {
		t.Fatalf("no wall was built for claude: %v", err)
	}
	if got.Home != home || slices.Contains(got.Keep, home) || !slices.Equal(got.State, harness.State([]string{"HOME=" + home})) {
		t.Fatalf("claude's wall: HOME %s, keep %v, state %v; want the person's home, not kept, and every CLI's state", got.Home, got.Keep, got.State)
	}
	// It makes only claude's own state, never codex's (found in review on #328).
	if want := harness.StateOf(h(t, "claude").Info(), []string{"HOME=" + home}); !slices.Equal(got.Make, want) {
		t.Fatalf("claude's wall makes %v, want claude's own state %v", got.Make, want)
	}
	// A Direct agy turn runs in the person's home, as before.
	if !h(t, "agy").Info().WallHome {
		t.Fatal("agy does not say it runs in the session's home in a wall")
	}
}

func h(t *testing.T, name string) harness.Harness {
	t.Helper()
	x, ok := harness.Get(name)
	if !ok {
		t.Fatalf("no harness %s", name)
	}
	return x
}

// linkHome never follows a link a turn left in the session's home out of
// it: a .gemini that points at a project gets no link put into the project.
// A link already right is kept; a file a turn put at the name goes.
func TestLinkHomeStaysInTheHome(t *testing.T) {
	realHome, sessionHome, project := realTemp(t), realTemp(t), realTemp(t)
	rel := ".gemini/antigravity-cli/antigravity-oauth-token"
	login := filepath.Join(realHome, rel)
	if err := os.MkdirAll(filepath.Dir(login), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(login, []byte("token"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(project, filepath.Join(sessionHome, ".gemini")); err != nil {
		t.Fatal(err)
	}
	if err := linkHome(sessionHome, realHome, []string{rel}); err == nil {
		t.Error("a link out of the session's home was followed")
	}
	if entries, _ := os.ReadDir(project); len(entries) != 0 {
		t.Fatalf("the project got %v", entries)
	}
	os.Remove(filepath.Join(sessionHome, ".gemini"))
	// A file a turn put where the link goes.
	if err := os.MkdirAll(filepath.Join(sessionHome, filepath.Dir(rel)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessionHome, rel), []byte("planted"), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := linkHome(sessionHome, realHome, []string{rel}); err != nil {
			t.Fatal(err)
		}
		if to, err := os.Readlink(filepath.Join(sessionHome, rel)); err != nil || to != login {
			t.Fatalf("the link: %q %v", to, err)
		}
	}
	// A login the person does not have is not linked.
	if err := linkHome(sessionHome, realHome, []string{".nothing/here"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(sessionHome, ".nothing")); err == nil {
		t.Error("a link to a missing login was made")
	}
}

// Codex on a key on a compute runner runs in the session's own home, where
// its CODEX_HOME is too: the wall makes its state there, by the turn's own
// environment, and never in the runner's home, which that turn's codex
// does not use (found in review on #328).
func TestCodexInASessionHomeMakesNoStateInThePersonsHome(t *testing.T) {
	var got Wall
	e, home, _ := wallHomeEngine(t, &got, nil)
	e.cfg.Personal = false
	_, err := e.Start(Request{Harness: "codex", Folder: realTemp(t), Copy: true, Temp: realTemp(t), Prompt: "hi"})
	if err == nil || got.Level == "" {
		t.Fatalf("no wall was built: %v", err)
	}
	if got.Home == home || !slices.Contains(got.Keep, got.Home) {
		t.Fatalf("codex on a key ran in %s, want a home of the session's own", got.Home)
	}
	if len(got.Make) == 0 {
		t.Fatal("codex's wall makes none of its state")
	}
	for _, p := range got.Make {
		if p.Root != filepath.Join(got.Home, ".codex") {
			t.Errorf("codex's wall makes %v, want it in the session's CODEX_HOME %s", p, filepath.Join(got.Home, ".codex"))
		}
	}
}
