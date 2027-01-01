//go:build integration

package main

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/folders"
)

// credentialPlaces are the places a runner writes a credential to a file
// (for a turn, or its own), each as its path from the runner's folder
// ("TMPDIR/" for the runner's temp folder, "FOLDER/" for the registered
// folder, "TURNTEMPS/" for the runner's folder of turns' temp folders,
// engine.TurnTemps). The list only shrinks: a credential found in a file
// no entry names fails TestXProcNoCredentialOutsideTheListedPlaces until it
// is listed here, and so does an entry no turn wrote.
var credentialPlaces = []struct{ where, path string }{
	// run/run.go newToolsFolder: agy reads its tool server, with the
	// turn's token, from a file (harness/agy.go ToolsFiles).
	{"a turn's tool server file, in the runner's state",
		`^state/tools/agentbus-tools-[0-9a-f]+/\.agents/mcp_config\.json$`},
	// Not a turn's: the runner's own sign-in to control.
	{"the runner's own sign-in, in its state", `^state/runner\.json$`},
}

// tokenShape lives in credscan_test.go (findCredTokens).

// Every credential a runner writes to a file is at a listed place, with control and
// a runner in separate processes: two agy turns, one on its own login and one on a
// key, each with its token in a tool server file, and a claude turn, which writes
// none. No turn has a wall, so a place says where a credential lies and not who can
// read it: each turn's program runs as the runner's user. What it sees is the files
// there while the turns wait: a file written and gone before (a write through a
// temp file and a rename) is not seen.
func TestXProcNoCredentialOutsideTheListedPlaces(t *testing.T) {
	t.Parallel()
	x := startServer(t)
	tmp, err := filepath.EvalSymlinks(shortHome(t))
	if err != nil {
		t.Fatal(err)
	}
	release := filepath.Join(t.TempDir(), "release")
	x.setAgentEnv("ABTEST_FAKE_WAIT="+release, "TMPDIR="+tmp)
	folder := realTemp(t)
	x.addRunner("far", folder)
	root, err := filepath.EvalSymlinks(x.runnerHomes["far"])
	if err != nil {
		t.Fatal(err)
	}
	machine := ""
	for _, f := range x.folders() {
		machine = f.Machine
	}
	start := func(agent string) turnStart {
		t.Helper()
		var ws struct{ Workspace string }
		if code, wb := x.post("/api/v0/workspaces", map[string]any{"folder_ref": folders.Ref(folder), "machine": machine, "mode": "direct"}); code != 201 || json.Unmarshal(wb, &ws) != nil {
			t.Fatalf("a workspace: %d %s", code, wb)
		}
		code, sb := x.post("/api/v0/sessions", map[string]any{"workspace": ws.Workspace})
		var s struct{ Session string }
		if code != 201 || json.Unmarshal(sb, &s) != nil {
			t.Fatalf("a session: %d %s", code, sb)
		}
		code, st := x.startTurnX(map[string]any{"session": s.Session, "agent": agent, "prompt": "hi"})
		if code/100 != 2 || st.Turn == "" {
			t.Fatalf("a turn of %s: %d %+v", agent, code, st)
		}
		return st
	}
	type found struct {
		rel    string
		tokens []string
	}
	realFolder, err := filepath.EvalSymlinks(folder)
	if err != nil {
		t.Fatal(err)
	}
	turnTemps := x.turnTempsOf(x.runnerHomes["far"])
	if r, err := filepath.EvalSymlinks(turnTemps); err == nil {
		turnTemps = r
	}
	scan := func() []found {
		var out []found
		// The runner's folder of turns' temp folders first, in the test's
		// own root (turnTempsOf), and a file there is named by it.
		listed := map[string]bool{}
		for _, top := range []struct{ dir, as string }{{turnTemps, "TURNTEMPS/"}, {root, ""}, {tmp, "TMPDIR/"}, {realFolder, "FOLDER/"}} {
			_ = filepath.WalkDir(top.dir, func(p string, d fs.DirEntry, err error) error {
				if err == nil && d.Type().IsRegular() && !listed[p] {
					listed[p] = true
					var b []byte
					if b, err = os.ReadFile(p); err == nil {
						if toks := findCredTokens(b); len(toks) > 0 {
							rel, _ := filepath.Rel(top.dir, p)
							out = append(out, found{top.as + filepath.ToSlash(rel), toks})
						}
					}
				}
				if scanMissed(err) {
					t.Errorf("a file the scan could not read: %s: %v", p, err)
				}
				return nil
			})
		}
		return out
	}
	toolFiles := func() int {
		n := 0
		for _, f := range scan() {
			if strings.HasSuffix(f.rel, "/mcp_config.json") {
				n++
			}
		}
		return n
	}

	x.setModelKey("gemini", "AIzaFakeKeyForTheTest0123456789abcdef")
	turns := []turnStart{
		start(claudeAgent(t, x, "Worker")),
		start(agentOf(t, x, map[string]any{"name": "agy on its key", "harness": "agy", "access": "api"})),
		start("agy"),
	}
	waitFor(t, "every turn to run", func() bool {
		return !slices.ContainsFunc(turns, func(st turnStart) bool { return x.turnState(st.Turn) != "working" })
	})
	waitFor(t, "both agy turns' tool server files", func() bool { return toolFiles() == 2 })

	seen, tokens := map[int]bool{}, map[string]bool{}
	for _, f := range scan() {
		place := -1
		for i, p := range credentialPlaces {
			if regexp.MustCompile(p.path).MatchString(f.rel) {
				place = i
			}
		}
		if place < 0 {
			t.Errorf("a credential in %s, at no listed place: list it in credentialPlaces", f.rel)
			continue
		}
		seen[place] = true
		if strings.HasSuffix(f.rel, "/mcp_config.json") {
			// Each turn's file holds that turn's token alone.
			for _, tok := range f.tokens {
				if tokens[tok] {
					t.Errorf("%s holds a token another turn's file holds", f.rel)
				}
				tokens[tok] = true
			}
		}
	}
	for i, p := range credentialPlaces {
		if !seen[i] {
			t.Errorf("credentialPlaces lists %q, which no turn wrote: remove it", p.where)
		}
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, st := range turns {
		waitFor(t, "turn "+st.Turn+" ended", func() bool { return hasKind(x.recordKinds(st.Session), "run.ended") })
	}
}
