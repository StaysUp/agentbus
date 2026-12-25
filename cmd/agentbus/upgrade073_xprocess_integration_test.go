//go:build integration

package main

// The upgrade to 0.7.3 across processes, on a data folder agentbus 0.7.1 wrote
// (tools/upgrade073/testdata): this build's server refuses the folder in one
// sentence; the program upgrades it; and then every session of an agent of each
// mode takes its next turn on a runner, a process of its own, the turn that
// waited over the upgrade runs, and each key works as it did.

import (
	"archive/tar"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/api"
	"github.com/staysup/agentbus/folders"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

type fixture071 struct {
	FolderRef              string `json:"folder_ref"`
	Machine                string
	Agents, Sessions, Keys map[string]string
	On, Waiting            string
}

// data071 unpacks 0.7.1's data folder into home, with its folder's reference
// that of folder, and a new value for each key it names: the fixture holds
// hashes only. It answers the values by the keys' names.
func data071(t *testing.T, home, folder string) (fixture071, map[string]string) {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "tools", "upgrade073", "testdata", "v071.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var fx fixture071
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
	for _, name := range []string{"first key", "script", "child", "below leaked", "made by Lead", "made by Gone", "cockpit, Dec 24"} {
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

func TestXProcUpgradeFromV071(t *testing.T) {
	t.Parallel()
	work := realTemp(t)
	x := &xproc{t: t, bin: agentbusBinary(t), serverHome: shortHome(t), agentEnv: fakeLoginVars(t)}
	fx, keys := data071(t, x.serverHome, work)
	env := append(ownEnv(t).Environ(), "AGENTBUS_HOME="+x.serverHome)

	refused := exec.Command(x.bin, "server", "-listen", "127.0.0.1:0")
	refused.Env = env
	out, err := refused.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "is from before agentbus 0.7.3") || !strings.Contains(string(out), "run upgrade073, which comes with this release") || strings.Contains(string(out), "go run") || strings.Count(strings.TrimSpace(string(out)), "\n") != 0 {
		t.Fatalf("the server on 0.7.1's folder: %v %q, want one sentence naming the program", err, out)
	}
	tool := filepath.Join(t.TempDir(), "upgrade073")
	build := exec.Command("go", "build", "-o", tool, "../../tools/upgrade073")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the program: %v\n%s", err, out)
	}
	if out, err := exec.Command(tool, x.serverHome).CombinedOutput(); err != nil {
		t.Fatalf("the upgrade: %v\n%s", err, out)
	}

	// Each agent's next turn tries to make a key. claude's session, named by its
	// harness alone, works in the folder as it is, so its turns are Direct.
	made := t.TempDir()
	names := map[string]string{"Lead": "201", "Builder": "403", "Boxed": "403", "claude": "201"}
	steps := map[string]any{}
	for name := range names {
		steps["after "+name] = []map[string]any{{"post": `/api/v0/keys {"name":"by ` + name + `"}`, "out": filepath.Join(made, name)}}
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
	completed := func(what, turn string) {
		t.Helper()
		waitFor(t, what+" to end", func() bool {
			s := x.turnState(turn)
			return s == queue.TurnCompleted || s == queue.TurnFailed || s == queue.TurnCanceled
		})
		if s := x.turnState(turn); s != queue.TurnCompleted {
			_, raw := x.get("/api/v0/turns/" + turn)
			t.Errorf("%s: %s, want completed: %s", what, s, raw)
		}
	}
	completed("the turn that waited over the upgrade", fx.Waiting)
	// 0.7.3's upgrade leaves a copy agent's limits to its mode, which decides
	// nothing now: the 0.7.4 upgrade writes them on its key. Until that script is
	// here, they are written by hand.
	for _, name := range []string{"Builder", "Boxed"} {
		key := keyOfAgent(t, x, fx.Agents[name])
		if code, raw := x.do("PATCH", "/api/v0/keys/"+key, map[string]any{"version": 1, "policy": map[string]any{"forbid": policy.CopyLines()}}); code != 200 {
			t.Fatalf("the lines of %s: %d %s", name, code, raw)
		}
	}
	// Each session's next turn runs, asked with a script's key, on the agent
	// it had: of each mode, and claude by its name.
	for _, name := range []string{"Lead", "Builder", "Boxed", "claude"} {
		code, raw := doAs(t, x, keys["script"], "POST", "/api/v0/turns", map[string]any{"session": fx.Sessions[name], "prompt": "after " + name})
		var st turnStart
		if code/100 != 2 || json.Unmarshal(raw, &st) != nil {
			t.Errorf("the next turn of %s's session: %d %s", name, code, raw)
			continue
		}
		completed(name+"'s next turn", st.Turn)
		// A Direct turn makes a key, as before, and no other does. The body
		// would hold its value, so it is not printed.
		if status, _ := readOut(t, filepath.Join(made, name)); status != names[name] {
			t.Errorf("%s's turn makes a key: %s, want %s", name, status, names[name])
		}
	}
	// The removed agent's session is refused as before.
	if code, raw := x.post("/api/v0/turns", map[string]any{"session": fx.Sessions["Gone"], "prompt": "after"}); code != http.StatusForbidden || !strings.Contains(string(raw), "was removed") {
		t.Errorf("a turn of the removed agent: %d %s, want 403", code, raw)
	}
	for name, want := range map[string]int{"first key": 200, "script": 200, "child": 200, "made by Lead": 200, "made by Gone": 200, "cockpit, Dec 24": 200, "below leaked": 401} {
		if code, _ := doAs(t, x, keys[name], "GET", "/api/v0/keys", nil); code != want { // at permissions
			t.Errorf("key %q after the upgrade: %d, want %d", name, code, want)
		}
	}
	// The on a script registered still delivers: Builder's turn is told to
	// Lead's session.
	waitFor(t, "the on's delivery to Lead's session", func() bool {
		_, raw := x.get("/api/v0/turns?session=" + fx.Sessions["Lead"])
		return strings.Contains(string(raw), `"kind":"result"`)
	})
}
