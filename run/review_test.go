package run

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/wall"
)

// A checkout may even point a project config at a file outside the wall.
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
				args := h.Args(harness.Turn{InWall: true, Hint: hint})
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
	spec := harness.Turn{InWall: true, Writes: harness.Writes{Edit: []string{"/private/scratch"}}}
	caller := turn{walled: true, scratch: "s1"}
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

// Read the actual settings sent to srt. Other checkouts and the source
// repository must be hidden. Only the session's scratch is writable here.
func TestReviewWall(t *testing.T) {
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	makeDir := func(name string) string {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	own, source := makeDir("work"), makeDir("source")
	first, second := makeDir("work/scratch/review-one"), makeDir("work/scratch/review-two")
	a, b := makeDir("work/scratch/a"), makeDir("work/scratch/b")
	for _, c := range []struct{ dir, scratch, other, otherScratch string }{{first, a, second, b}, {second, b, first, a}} {
		w := Wall{Folder: c.dir, Lift: filepath.Dir(c.dir), Own: []string{own}}
		Review{Dir: c.dir, Source: source}.wall(&w, c.scratch)
		if w.Lift != filepath.Dir(c.dir) || w.Folder != c.scratch || w.StartIn != c.dir {
			t.Fatal("the starter would change folder or allow writes in the checkout")
		}
		spec := wall.Spec{Dir: w.Folder, Own: w.Own, Data: w.Data, Read: w.Read, Keep: w.Keep, Lift: w.Lift, StartIn: w.StartIn}
		if runtime.GOOS == "linux" {
			// Command adds the bundled tools before building the settings.
			spec.Tools = &wall.Tools{Bwrap: "/tools/bwrap", Socat: "/tools/socat", Rg: "/tools/rg"}
		}
		settings, err := spec.Settings()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(settings)
		if err != nil {
			t.Fatal(err)
		}
		if err := wall.Check(raw, wall.Protected{Whole: []string{w.StartIn}, Ours: w.Own, Data: w.Data, Read: w.Read, Turn: []string{w.Folder}}); err != nil {
			t.Fatal(err)
		}
		reads, err := wall.Reads(raw)
		if err != nil || !reads(c.dir) || !reads(c.scratch) || reads(c.other) || reads(c.otherScratch) || reads(source) {
			t.Fatalf("read isolation: %v %s", err, raw)
		}
		write, err := spec.Writable()
		if err != nil || !slices.Contains(write, c.scratch) || slices.Contains(write, c.dir) {
			t.Fatalf("writable: %v %v", write, err)
		}
	}
}

func TestReviewRequiresBox(t *testing.T) {
	t.Parallel()
	for _, req := range []Request{{Review: &Review{}, Scratch: "a"}, {Review: &Review{}, Boxed: true}} {
		if _, err := (&Engine{}).Start(req); err == nil {
			t.Error("started without a boxed scratch")
		}
	}
}
