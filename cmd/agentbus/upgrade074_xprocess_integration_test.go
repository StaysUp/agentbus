//go:build integration

package main

// The upgrade to 0.7.4 across processes, on a data folder 0.7.3 wrote
// (tools/upgrade074/testdata): this build's server refuses the folder in one
// sentence; the program upgrades it; and then the turns that waited run, and each
// agent's next turn, on a runner, a process of its own: a Direct one with no box,
// and a Copy one in it that can neither make a key nor apply.

import (
	"archive/tar"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/api"
	"github.com/staysup/agentbus/folders"
	"github.com/staysup/agentbus/queue"
)

type fixture073 struct {
	FolderRef                       string `json:"folder_ref"`
	Machine                         string
	Agents, Sessions, Keys, Waiting map[string]string
}

// data073 unpacks 0.7.3's data folder into home, with its folder's reference
// that of folder, and a new value for each key it names: the fixture holds
// hashes only. It answers the values by the keys' names.
func data073(t *testing.T, home, folder string) (fixture073, map[string]string) {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "tools", "upgrade074", "testdata", "v073.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var fx fixture073
	for r := tar.NewReader(z); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		if h.Name == "fixture.json" {
			if err := json.Unmarshal(b, &fx); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.WriteFile(filepath.Join(home, filepath.Base(h.Name)), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	exec := func(file, query string, args ...any) {
		t.Helper()
		db, err := sql.Open("sqlite", filepath.Join(home, file))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	ref := folders.Ref(folder)
	exec("events.db", `UPDATE events SET data = replace(data, ?, ?)`, fx.FolderRef, ref)
	exec("jobs.db", `UPDATE jobs SET spec = replace(spec, ?, ?)`, fx.FolderRef, ref)
	exec("jobs.db", `UPDATE copies SET folder = replace(folder, ?, ?)`, fx.FolderRef, ref)
	values := map[string]string{}
	for _, name := range []string{"first key", "script", "key by Lead", "key by Flip", "key by Narrow", "below leaked"} {
		v, err := api.NewKey()
		if err != nil {
			t.Fatal(err)
		}
		values[name] = v
		exec("jobs.db", `UPDATE api_keys SET key_hash = ? WHERE name = ?`, api.HashOf(v), name)
	}
	if err := os.WriteFile(filepath.Join(home, tokenFile), []byte(values["first key"]+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return fx, values
}

func TestXProcUpgradeFromV073(t *testing.T) {
	t.Parallel()
	work := realTemp(t)
	x := &xproc{t: t, bin: agentbusBinary(t), serverHome: shortHome(t), agentEnv: fakeLoginVars(t)}
	fx, keys := data073(t, x.serverHome, work)
	env := append(ownEnv(t).Environ(), "AGENTBUS_HOME="+x.serverHome)

	refused := exec.Command(x.bin, "server", "-listen", "127.0.0.1:0")
	refused.Env = env
	out, err := refused.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "is of agentbus 0.7.3: run upgrade074, which comes with this release") || strings.Count(strings.TrimSpace(string(out)), "\n") != 0 {
		t.Fatalf("the server on 0.7.3's folder: %v %q, want one sentence naming the program", err, out)
	}
	tool := filepath.Join(t.TempDir(), "upgrade074")
	if out, err := exec.Command("go", "build", "-o", tool, "../../tools/upgrade074").CombinedOutput(); err != nil {
		t.Fatalf("build the program: %v\n%s", err, out)
	}
	if out, err := exec.Command(tool, x.serverHome).CombinedOutput(); err != nil {
		t.Fatalf("the upgrade: %v\n%s", err, out)
	}

	// Each next turn tries to make a key, and to apply. claude, named by itself,
	// works in the folder as it is, as the Direct agents do.
	names := []string{"Lead", "Chained", "claude", "Builder", "Boxed"}
	copies := map[string]bool{"Builder": true, "Boxed": true}
	made := t.TempDir()
	outF := func(name, what string) string { return filepath.Join(made, name+"."+what) }
	workspaces, steps := map[string]string{}, map[string]any{}
	events, err := sql.Open("sqlite", filepath.Join(x.serverHome, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		var ws string
		if err := events.QueryRow(`SELECT json_extract(data, '$.workspace') FROM events WHERE json_extract(data, '$.session') = ? AND json_extract(data, '$.workspace') IS NOT NULL LIMIT 1`, fx.Sessions[name]).Scan(&ws); err != nil {
			t.Fatal(name, err)
		}
		workspaces[name] = ws
	}
	events.Close()
	for _, name := range names {
		steps["after "+name] = []map[string]any{
			{"post": `/api/v0/keys {"name":"after ` + name + `"}`, "out": outF(name, "key")},
			{"post": `/api/v0/workspaces/` + workspaces["Builder"] + `/apply {}`, "out": outF(name, "apply")}}
	}
	raw, _ := json.Marshal(steps)
	x.setAgentEnv("ABTEST_FAKE_STEPS="+string(raw), `ABTEST_FAKE_STDOUT={"type":"result","session_id":"new","result":"done"}`)
	addr, cmd, done := x.spawnProc(t, "server", []string{"server", "-listen", "127.0.0.1:0"}, env, reListening)
	x.control = &xControl{env: env, cmd: cmd, done: done}
	x.base, x.tok = "http://"+addr, keys["first key"]
	home := t.TempDir()
	if err := os.MkdirAll(stateOf(home), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateOf(home), "folders.json"), []byte(`{"machine":"`+fx.Machine+`","folders":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	x.startRunnerAt(x.base, "box", home, work)
	// ended waits for turn of session, and says whether it ran and in which wall.
	ended := func(what, session, turn, wall string) {
		t.Helper()
		waitFor(t, what+" to end", func() bool {
			s := x.turnState(turn)
			return s == queue.TurnCompleted || s == queue.TurnFailed || s == queue.TurnCanceled
		})
		if s := x.turnState(turn); s != queue.TurnCompleted {
			_, raw := x.get("/api/v0/turns/" + turn)
			t.Errorf("%s: %s, want completed: %s", what, s, raw)
			return
		}
		_, raw := x.get("/api/v0/sessions/" + session + "/events")
		var page struct {
			Events []struct {
				Turn string
				Wall *struct{ Level string }
			}
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			t.Fatal(err)
		}
		level := "none told"
		for _, e := range page.Events {
			if e.Turn == turn && e.Wall != nil {
				level = e.Wall.Level
			}
		}
		if level != wall {
			t.Errorf("%s ran in the wall %q, want %q", what, level, wall)
		}
	}
	for _, name := range []string{"Lead", "claude"} {
		ended("the turn of "+name+" that waited over the upgrade", fx.Sessions[name], fx.Waiting[name], "direct")
	}
	for _, name := range names {
		code, raw := doAs(t, x, keys["script"], "POST", "/api/v0/turns", map[string]any{"session": fx.Sessions[name], "prompt": "after " + name})
		var st turnStart
		if code/100 != 2 || json.Unmarshal(raw, &st) != nil {
			t.Errorf("the next turn of %s's session: %d %s", name, code, raw)
			continue
		}
		wall := "direct"
		if copies[name] {
			wall = "copy"
		}
		ended(name+"'s next turn", fx.Sessions[name], st.Turn, wall)
		// The body of a key made holds its value, so it is not printed. Chained
		// is below a key that forbids permissions, as before. Builder's copy is
		// closed, so an apply that may be asked for is refused for that.
		key, _ := readOut(t, outF(name, "key"))
		apply, _ := readOut(t, outF(name, "apply"))
		if want := map[bool]string{true: "201", false: "403"}[name == "Lead" || name == "claude"]; key != want {
			t.Errorf("%s's turn makes a key: %s, want %s", name, key, want)
		}
		if (apply == "403") != copies[name] {
			t.Errorf("%s's turn applies a copy: %s, want 403: %v", name, apply, copies[name])
		}
	}
	// A key the Copy agent Flip made keeps what it had, and one below lines of
	// Narrow's own loses permissions, as the program says. One that had ended
	// stays so.
	for name, want := range map[string]int{"first key": 200, "script": 200, "key by Lead": 200, "key by Flip": 200, "key by Narrow": 403, "below leaked": 401} {
		if code, _ := doAs(t, x, keys[name], "GET", "/api/v0/keys", nil); code != want { // at permissions
			t.Errorf("key %q after the upgrade: %d, want %d", name, code, want)
		}
	}
	// The record says what the upgrade changed.
	waitFor(t, "the upgrade's changes in the record", func() bool {
		db, err := sql.Open("sqlite", "file:"+filepath.Join(x.serverHome, "events.db")+"?mode=ro")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var lines, agents int
		if err := db.QueryRow(`SELECT COUNT(*) FILTER (WHERE kind = 'key.updated'), COUNT(*) FILTER (WHERE kind = 'settings.changed' AND data LIKE ?) FROM events`, "%"+fx.Agents["Lead"]+".box%").Scan(&lines, &agents); err != nil {
			return false
		}
		return lines >= 8 && agents == 1
	})
}
