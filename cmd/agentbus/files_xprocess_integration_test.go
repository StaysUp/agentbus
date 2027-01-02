//go:build integration

package main

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/filestore"
	"github.com/staysup/agentbus/filestore/filestoretest"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/homefiles"
	"github.com/staysup/agentbus/packages/packagestest"
)

// putFile writes an agent's file with the bytes as they are, and removeFile
// takes one out.
func (x *xproc) putFile(agent, path, body string) {
	x.t.Helper()
	if code, raw := x.agentFile("PUT", agent, path, body); code != http.StatusOK {
		x.t.Fatalf("PUT %s: %d %s", path, code, raw)
	}
}

func (x *xproc) removeFile(agent, path string) {
	x.t.Helper()
	if code, raw := x.agentFile("DELETE", agent, path, ""); code != http.StatusNoContent {
		x.t.Fatalf("DELETE %s: %d %s", path, code, raw)
	}
}

func (x *xproc) agentFile(method, agent, path, body string) (int, string) {
	x.t.Helper()
	req, err := http.NewRequest(method, x.base+"/api/v0/agents/"+agent+"/files/"+path, strings.NewReader(body))
	if err != nil {
		x.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+x.tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		x.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		x.t.Fatal(err)
	}
	return resp.StatusCode, string(b)
}

// saveAgent makes an agent of fields, with a home of its own, and answers its id.
func (x *xproc) saveAgent(fields map[string]any) string {
	x.t.Helper()
	fields["mode"], fields["home"] = "direct", "agent"
	code, raw := x.post("/api/v0/agents", packagestest.Fields(fields))
	var made struct{ ID string }
	if code != 201 || json.Unmarshal(raw, &made) != nil || made.ID == "" {
		x.t.Fatalf("saving the agent: %d %s", code, raw)
	}
	return made.ID
}

// runAgent runs one turn of agent on f and answers its run.started event.
func (x *xproc) runAgent(agent string, f xFolder) (run event.Event) {
	x.t.Helper()
	code, st := x.startTurnX(map[string]any{"folder_ref": f.Ref, "machine": f.Machine, "agent": agent, "prompt": "work"})
	if code/100 != 2 {
		x.t.Fatalf("the turn: %d %+v", code, st)
	}
	x.waitTurnEnd(st.Turn, "completed")
	for _, ev := range x.sessionEvents(st.Session) {
		if ev.Kind == event.RunStarted {
			run = ev
		}
	}
	return run
}

// An agent's files are control's at every turn's start, on each machine: control
// and two runner processes. A file written with PUT, text or not, in a skill's
// folder or not, is in both homes at the next turn, and a removed one leaves both.
// A file changed in one home is put back there, and the changed one is kept and
// named in the run's record. A home that is gone is built again the same. A turn
// whose home holds the files as they are fetches none: it runs while the store
// has none of them. One that needs a file the store cannot give ends failed before
// its agent starts. No path, hash or byte of a file reaches a log.
func TestXProcAgentFilesAreControlsOnEachMachine(t *testing.T) {
	t.Parallel()
	x := startServer(t)
	mark := filepath.Join(t.TempDir(), "ran")
	x.setAgentEnv("ABTEST_FAKE_STDOUT=done", "ABTEST_FAKE_MARK="+mark)
	machines, folders := []string{"one", "two"}, map[string]xFolder{}
	for i, m := range machines {
		x.addRunner(m, realTemp(t))
		x.waitFolders(i + 1)
		for _, f := range x.folders() {
			if !slices.Contains(slices.Collect(maps.Values(folders)), f) {
				folders[m] = f
			}
		}
	}
	const skill, logo = "skills/draw/SKILL.md", "skills/draw/img/logo.png"
	const notText = "\x89PNG\x00\xff\xfeMARKBYTES"
	agent := x.saveAgent(map[string]any{"name": "Builder", "harness": "claude", "access": "subscription", "files": map[string]string{"CLAUDE.md": "rules v1\n"}})
	x.putFile(agent, skill, "draw v1\n")
	x.putFile(agent, logo, notText)
	files := map[string]string{"CLAUDE.md": "rules v1\n", skill: "draw v1\n", logo: notText}

	home := func(machine string) string {
		return filepath.Join(x.runnerHomes[machine], "work", "homes", "agents", agent)
	}
	// turn runs one turn on machine. Its home then holds control's files and no
	// other of theirs, and its record names those written, and the texts kept.
	turn := func(machine string, written []string, kept map[string]string) {
		t.Helper()
		run := x.runAgent(agent, folders[machine])
		if !slices.Equal(run.HomeWritten, written) || len(run.HomeKept) != len(kept) {
			t.Errorf("on %s the record says written %q, kept %q, want %q and %v", machine, run.HomeWritten, run.HomeKept, written, kept)
		}
		for _, at := range run.HomeKept {
			_, name, _ := strings.Cut(strings.TrimPrefix(at, "memory-kept/"), "/")
			if b, err := os.ReadFile(filepath.Join(home(machine), at)); err != nil || kept[name] != string(b) || len(b) == 0 {
				t.Errorf("on %s %s holds %q, %v, want one of %q", machine, at, b, err, kept)
			}
		}
		if got := givenFiles(t, filepath.Join(home(machine), ".claude")); !maps.Equal(got, files) {
			t.Errorf("on %s the home holds %q, want %q", machine, got, files)
		}
	}
	all := []string{"CLAUDE.md", skill, logo}
	for _, m := range machines {
		turn(m, all, nil)
	}

	// Edits on control: of a text, and of a skill's file that is none.
	files["CLAUDE.md"], files[logo] = "rules v2\n", notText+"2"
	x.putFile(agent, "CLAUDE.md", files["CLAUDE.md"])
	x.putFile(agent, logo, files[logo])
	for _, m := range machines {
		turn(m, []string{"CLAUDE.md", logo}, nil)
	}

	// A change in one home, as a tool saves a file: renamed over it.
	at := filepath.Join(home("one"), ".claude", skill)
	if err := os.WriteFile(at+".tmp", []byte("the agent's own\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(at+".tmp", at); err != nil {
		t.Fatal(err)
	}
	turn("one", []string{skill}, map[string]string{".claude/" + skill: "the agent's own\n"})

	// A file control no longer has.
	delete(files, logo)
	x.removeFile(agent, logo)
	for _, m := range machines {
		turn(m, nil, nil)
	}

	// The store without its files: a turn that needs none of them runs. One whose
	// home is gone ends failed, and no agent runs.
	store := filepath.Join(x.serverHome, filesDir)
	if err := os.Rename(store, store+".away"); err != nil {
		t.Fatal(err)
	}
	// Control holds the folder open, so it goes on reading the one moved: each
	// file is damaged where it is.
	damage := func(b func(was []byte) []byte) {
		t.Helper()
		err := filepath.WalkDir(store+".away", func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			was, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			return os.WriteFile(p, b(was), 0o600)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	damage(func(was []byte) []byte { return append(was, '!') })
	for _, m := range machines {
		turn(m, nil, nil)
	}
	if err := os.Rename(home("two"), home("two")+".away"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(mark); err != nil {
		t.Fatal(err)
	}
	code, st := x.startTurnX(map[string]any{"folder_ref": folders["two"].Ref, "machine": folders["two"].Machine, "agent": agent, "prompt": "work"})
	if code/100 != 2 {
		t.Fatalf("the turn: %d %+v", code, st)
	}
	x.waitTurnEnd(st.Turn, "failed")
	if _, why := x.turnOf(st.Turn); !strings.Contains(why, "control's file store no longer holds one of them whole") {
		t.Errorf("the turn with a damaged file ended %q", why)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("the agent ran without its files")
	}

	// Whole again, the home that is gone is built the same.
	damage(func(was []byte) []byte { return was[:len(was)-1] })
	turn("two", []string{"CLAUDE.md", skill}, nil)

	logs := x.logText()
	for _, dir := range append(slices.Collect(maps.Values(x.runnerHomes)), x.serverHome) {
		paths, _ := filepath.Glob(filepath.Join(dir, "logs", "*"))
		for _, p := range paths {
			if b, err := os.ReadFile(p); err == nil {
				logs += string(b)
			}
		}
	}
	if !strings.Contains(logs, "/files/...") {
		t.Error("no log line of a write of a file was read, so what follows proves nothing")
	}
	for _, s := range []string{"skills/draw", "SKILL.md", "logo.png", "MARKBYTES", "rules v1", homefiles.FileOf([]byte("rules v1\n")).Hash, homefiles.FileOf([]byte(notText)).Hash} {
		if strings.Contains(logs, s) {
			t.Errorf("a log holds %q", s)
		}
	}
}

// An agent of each of the four tools gets its instruction file and a skill where
// its tool reads them, on a runner of its own process.
func TestXProcAgentFilesOfEachTool(t *testing.T) {
	t.Parallel()
	x := startServer(t)
	x.setAgentEnv("ABTEST_FAKE_STDOUT=done")
	x.setModelKey("gemini", "AIzaFakeKeyForTheTest0123456789abcdef")
	x.setModelKey("openai", "sk-FakeKeyForTheTest0123456789abcdef")
	x.setModelKey("openrouter", testORKey)
	x.addRunner("far", realTemp(t))
	x.waitFolders(1)
	for _, c := range []struct {
		fields             map[string]any
		instructions, dirs string
		skills             string
	}{
		{map[string]any{"harness": "claude", "access": "subscription"}, "CLAUDE.md", ".claude", "skills"},
		{map[string]any{"harness": "codex", "access": "api"}, "AGENTS.md", ".codex", "skills"},
		{map[string]any{"harness": "agy", "access": "api"}, "GEMINI.md", ".gemini", "config/skills"},
		{map[string]any{"harness": "opencode", "access": "openrouter", "model": "z-ai/glm-5.3-flash", "key_env": "AB_TEST_OR_KEY"}, "AGENTS.md", ".config/opencode", "skills"},
	} {
		name := c.fields["harness"].(string)
		c.fields["name"] = name + " builder"
		agent := x.saveAgent(c.fields)
		skill := c.skills + "/draw/bin/draw.sh"
		x.putFile(agent, c.instructions, "the rules\n")
		x.putFile(agent, skill, "#!/bin/sh\n")
		run := x.runAgent(agent, x.folders()[0])
		want := []string{c.instructions, skill}
		slices.Sort(want)
		if !slices.Equal(run.HomeWritten, want) {
			t.Errorf("%s: written %q, want %q", name, run.HomeWritten, want)
		}
		dir := filepath.Join(x.runnerHomes["far"], "work", "homes", "agents", agent, c.dirs)
		for p, want := range map[string]string{c.instructions: "the rules\n", skill: "#!/bin/sh\n"} {
			if b, err := os.ReadFile(filepath.Join(dir, p)); err != nil || string(b) != want {
				t.Errorf("%s: %s holds %q, %v", name, p, b, err)
			}
		}
	}
	tools := 0
	for _, h := range harness.All() {
		if h.Info().Instructions != "" {
			tools++
		}
	}
	if tools != 4 {
		t.Errorf("%d tools take files: give a new one its case here", tools)
	}
}

// Control's store, as control opens it in its data folder, passes every test of
// a store.
func TestControlsFileStorePassesTheSet(t *testing.T) {
	t.Parallel()
	filestoretest.Run(t, func(t *testing.T) filestoretest.Adapter {
		home := t.TempDir()
		root, err := openFiles(home)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { root.Close() })
		return filestoretest.Adapter{Store: filestore.NewDisk(root), Damage: func(t *testing.T, h string, b []byte) {
			if err := os.WriteFile(filepath.Join(home, filesDir, h[:2], h), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}}
	})
}

// givenFiles are the files below dir that an agent can be given, path to bytes:
// the .md files, and those of its skills.
func givenFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	got := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if rel = filepath.ToSlash(rel); !strings.HasSuffix(rel, ".md") && !strings.HasPrefix(rel, "skills/") {
			return nil
		}
		b, err := os.ReadFile(p)
		got[rel] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}
