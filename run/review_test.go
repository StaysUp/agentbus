package run

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/store"
)

// A checkout may even point a project config at a file outside the checkout.
// Fail on the host's attempt to discover it, independent of file contents.
type reviewGuard struct {
	harness.Harness
	t        *testing.T
	checkout string
}

func (g reviewGuard) OwnInstructions(env []string, folder string) string {
	if folder != filepath.Dir(g.checkout) {
		g.t.Fatal("host checked instructions in the review checkout")
	}
	return g.Harness.OwnInstructions(env, folder)
}

func (g reviewGuard) Native(*os.Root, string) bool {
	g.t.Fatal("host read a review folder document")
	return false
}

func TestReviewInstructions(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, FolderDoc), []byte("private document"), 0o600); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("developer_instructions = 'mine'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := []string{"CODEX_HOME=" + home}
	e := &Engine{cfg: Config{Logf: t.Logf, ReplayBase: func(string, string) (ReplayPlan, error) { return ReplayPlan{}, nil }}}
	for _, name := range []string{"claude", "codex"} {
		h, ok := harness.Get(name)
		if !ok {
			t.Fatal(name)
		}
		caller := turn{harness: name, folder: folder, prompt: "check", review: &Review{Dir: folder, Commit: strings.Repeat("a", 40)}}
		guard := reviewGuard{h, t, folder}
		if hint, added, notes := e.turnInstructions(caller, guard, env, true, nil, ""); hint != "" || len(added)+len(notes) != 0 {
			t.Fatal("review without replay overrode the harness's instructions")
		}
		caller.note = func(string) {}
		for _, sha := range []string{strings.Repeat("a", 40), strings.Repeat("b", 64)} {
			caller.review.Commit = sha
			hint, added, notes := e.turnInstructions(caller, guard, env, true, nil, "")
			if hint != "" || len(added) != 0 || len(notes) != 1 || !strings.Contains(notes[0], sha) ||
				!strings.Contains(notes[0], "$AGENTBUS_TEST_DIR") || !strings.Contains(notes[0], "run_command is unavailable") ||
				strings.Contains(notes[0], "private document") || strings.Contains(notes[0], folder) {
				t.Errorf("%s review: hint %q, added %v, notes %v", name, hint, added, notes)
			}
		}
		caller.review = nil
		hint, _, _ := e.turnInstructions(caller, h, env, true, nil, "")
		if (name == "codex") != (hint == "") {
			t.Errorf("%s ordinary turn: hint %q", name, hint)
		}
	}
}

func TestReviewAgentRole(t *testing.T) {
	t.Parallel()
	folder := filepath.Join(t.TempDir(), "checkout")
	role := "first line\n\n" + strings.Repeat("r", (16<<10)-len("first line\n\nlast")) + "last"
	want := contextText(agentText("Reviewer", role))
	for _, name := range []string{"claude", "codex"} {
		h, ok := harness.Get(name)
		if !ok {
			t.Fatal(name)
		}
		guard := reviewGuard{h, t, folder}
		for _, replay := range []bool{false, true} {
			e := &Engine{cfg: Config{Logf: t.Logf}}
			if replay {
				e.cfg.ReplayBase = func(string, string) (ReplayPlan, error) { return ReplayPlan{}, nil }
			}
			caller := turn{harness: name, folder: folder, prompt: "check", note: func(string) {},
				agentName: "Reviewer", agentDescription: role, review: &Review{Dir: folder, Commit: strings.Repeat("a", 40)}}
			if name == "codex" && !replay {
				caller.review.ProjectConfig = true
				if hint, added, notes := e.turnInstructions(caller, guard, nil, true, nil, ""); hint != "" || len(added)+len(notes) != 0 {
					t.Fatal("overrode a possible project instruction")
				}
				caller.review.ProjectConfig = false
				for _, path := range []string{"relative", folder, filepath.Join(folder, ".codex")} {
					if hint, added, notes := e.turnInstructions(caller, guard, []string{"CODEX_HOME=" + path}, true, nil, ""); hint != "" || len(added)+len(notes) != 0 {
						t.Fatal("used instructions with a home in the checkout")
					}
				}
			}
			home := t.TempDir()
			env := []string{"CODEX_HOME=" + home}
			for _, own := range []bool{false, true} {
				if own {
					if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("developer_instructions = 'mine'\n"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				hint, added, notes := e.turnInstructions(caller, guard, env, true, nil, "")
				switch {
				case replay:
					if hint != "" || len(added) != 0 || len(notes) != 2 || notes[0] != want || !strings.Contains(notes[1], caller.review.Commit) {
						t.Errorf("%s: lost review role or changed instruction priority with replay (own=%v)", name, own)
					}
				case own && name == "codex":
					if hint != "" || len(added)+len(notes) != 0 {
						t.Error("overrode personal instructions")
					}
				default:
					if hint != want || len(added) != 1 || added[0].Text != want || len(notes) != 0 {
						t.Errorf("%s: lost review role without replay (own=%v)", name, own)
					}
				}
			}
		}
	}
}

func TestReviewAppendedRole(t *testing.T) {
	t.Parallel()
	folder := filepath.Join(t.TempDir(), "checkout")
	role := "first\n" + strings.Repeat("x", (16<<10)-len("first\nlast")) + "last"
	want := contextText(agentText("Reviewer", role))
	e := &Engine{cfg: Config{Logf: t.Logf}}
	for _, name := range []string{"claude", "codex"} {
		h, ok := harness.Get(name)
		if !ok {
			t.Fatal(name)
		}
		guard := reviewGuard{h, t, folder}
		for _, c := range []struct{ project, relative bool }{{true, false}, {false, true}, {true, true}, {false, false}} {
			home := t.TempDir()
			if c.relative {
				home = "relative"
			}
			env := []string{h.Info().ConfigEnv + "=" + home}
			caller := turn{harness: name, folder: folder, agentName: "Reviewer", agentDescription: role,
				prompt: "--append-system-prompt", model: "--append-system-prompt",
				review: &Review{Dir: folder, ProjectConfig: c.project}, note: func(string) { t.Fatal("no replay") }}
			hint, added, notes := e.turnInstructions(caller, guard, env, true, nil, "")
			if name == "codex" && (c.project || c.relative) {
				if hint != "" || len(added)+len(notes) != 0 {
					t.Errorf("overrode a possible configuration: %+v", c)
				}
				continue
			}
			if hint != want || len(added) != 1 || added[0].Text != want || len(notes) != 0 {
				t.Errorf("%s lost role without replay: %+v", name, c)
				continue
			}
			if name == "claude" {
				args := h.Args(harness.Turn{NoLimits: true, Hint: hint})
				_, files := h.(harness.ArgFiler).ArgFiles(args, t.TempDir())
				if string(files["instructions.md"]) != want {
					t.Error("did not append the whole role")
				}
			}
		}
	}
}

func TestReviewCommandLimit(t *testing.T) {
	t.Parallel()
	h, ok := harness.Get("claude")
	if !ok {
		t.Fatal("no claude harness")
	}
	spec := harness.Turn{NoLimits: true, Writes: harness.Writes{Edit: []string{"/private/scratch"}}}
	caller := turn{scratch: "s1"}
	for _, sha := range []string{"", strings.Repeat("a", 40), strings.Repeat("b", 64), ""} {
		caller.review = nil
		if sha != "" {
			caller.review = &Review{Commit: sha, Dir: "/private/checkout"}
		}
		limit := caller.commandLimit(h, spec)
		if (limit == "") != (sha == "") || sha != "" && (!strings.Contains(limit, "checkout") || strings.Contains(limit, "/private")) {
			t.Errorf("commit %q: command limit %q", sha, limit)
		}
	}
}

func TestReviewRequiresCheckout(t *testing.T) {
	t.Parallel()
	for _, req := range []Request{
		{Prompt: "review", Harness: "agy", Scratch: "a", Review: &Review{}},
		{Prompt: "review", Harness: "agy", Review: &Review{Dir: "/dir", Source: "/repo", Commit: strings.Repeat("a", 40)}},
	} {
		_, err := (&Engine{}).Start(req)
		if r, ok := err.(*Refusal); !ok || r.Status != http.StatusConflict || r.Msg != "a review needs its own scratch and a verified checkout" {
			t.Errorf("wrong refusal for missing checkout or scratch: %v", err)
		}
	}
}

// Stop at the wire, after the engine has chosen how to continue and
// before it creates a home, writes a record or starts a process.
type reviewHistory struct {
	prior       store.Continuation
	transcripts int
}

func (h *reviewHistory) Continuation(string) (store.Continuation, error) { return h.prior, nil }
func (*reviewHistory) UsedReplay(string) (bool, error)                   { return false, nil }
func (h *reviewHistory) Transcript(string) ([]store.TranscriptTurn, error) {
	h.transcripts++
	return []store.TranscriptTurn{{Prompt: "previous work"}}, nil
}

func TestReviewContinuity(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		harness                    string
		lastReview, review, replay bool
	}{
		{"agy", false, false, false},
		{"agy", false, true, false},
		{"agy", true, true, false},
		{"agy", true, false, false},
		{"claude", false, true, true},
		{"codex", true, true, true},
		{"opencode", true, false, true},
	} {
		history := &reviewHistory{prior: store.Continuation{Known: true, Ran: true, Harness: c.harness, Folder: "/scratch", ResumeID: "conv-1", RanSinceResume: c.lastReview, Access: harness.API}}
		stop := refuse(http.StatusNotFound, "stopped at the wire")
		e := &Engine{cfg: Config{History: history, Logf: t.Logf, Wire: func(string, string, Access) (Launch, error) { return Launch{}, stop }}}
		replayed := false
		if c.replay {
			e.cfg.ReplayBase = func(string, string) (ReplayPlan, error) {
				replayed = true
				return ReplayPlan{Turn: "t_previous"}, nil
			}
		}
		req := Request{Harness: c.harness, Session: "s1", Scratch: "s1", Made: true, Prompt: "next", Access: harness.API, StandIn: "stand-in"}
		if c.review {
			req.Review = &Review{Dir: "/checkout", Source: "/source", Commit: strings.Repeat("a", 40), Scratch: "/scratch"}
		}
		_, err := e.Start(req)
		wantText := !c.replay && (c.lastReview || c.review)
		if err != stop || replayed != c.replay || (history.transcripts == 1) != wantText {
			t.Errorf("%+v: replay %t, transcripts %d, error %v", c, replayed, history.transcripts, err)
		}
	}
}

// A review has two working folders for 0.8's file-tool marks. Paths
// through a link in scratch still count as outside if they leave both.
func TestReviewScratchMarks(t *testing.T) {
	t.Parallel()
	h, _ := harness.Get("opencode")
	scratch, source := t.TempDir(), t.TempDir()
	f := newTurnFiles(h.Info().FileTools, t.TempDir(), t.TempDir(), t.TempDir(), scratch)
	if f == nil {
		t.Fatal("no review file marks")
	}
	f.mounts = func() ([]string, error) { return nil, nil }
	link(t, source, filepath.Join(scratch, "away"))
	if f.outside([]string{filepath.Join(scratch, "test")}, true) || !f.outside([]string{filepath.Join(scratch, "away", "file")}, true) {
		t.Error("a review's test files and a link out must have different marks")
	}
}

func TestReviewRunnerEnv(t *testing.T) {
	t.Parallel()
	env := reviewEnv([]string{"PATH=/personal", "HOME=/private", "CLOUD_KEY=private", "GIT_CONFIG=/private", "LD_PRELOAD=private"})
	if envValue(env, "PATH") == "" || strings.Contains(strings.Join(env, " "), "private") || strings.Contains(envValue(env, "PATH"), "personal") {
		t.Error("review inherited the runner's paths or credentials")
	}
}
