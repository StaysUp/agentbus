//go:build integration

package main

// The upgrade to 0.7.5 across processes, on a data folder 0.7.4 wrote
// (tools/upgrade075/testdata): this build's server refuses the folder in one
// sentence; the program lists what is archived and stops, and does the upgrade
// once told; and then an old session goes on where it worked, on a runner, a
// process of its own, and an archived one is removed, its waiting turn with it.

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
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/folders"
	"github.com/staysup/agentbus/queue"
)

type fixture074 struct {
	FolderRef              string `json:"folder_ref"`
	Machine, Waits         string
	Agents, Keys, Sessions map[string]string
}

// data074 unpacks 0.7.4's data folder into home, with its folder's reference
// that of folder, and a new value for its first key: the fixture holds hashes
// only.
func data074(t *testing.T, home, folder string) (fx fixture074, key string) {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "tools", "upgrade075", "testdata", "v074.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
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
	fx.FolderRef = ref
	if key, err = api.NewKey(); err != nil {
		t.Fatal(err)
	}
	exec("jobs.db", `UPDATE api_keys SET key_hash = ? WHERE name = ?`, api.HashOf(key), firstKeyName)
	if err := os.WriteFile(filepath.Join(home, tokenFile), []byte(key+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return fx, key
}

func TestXProcUpgradeFromV074(t *testing.T) {
	t.Parallel()
	work := realTemp(t)
	x := &xproc{t: t, bin: agentbusBinary(t), serverHome: shortHome(t), agentEnv: fakeLoginVars(t)}
	fx, key := data074(t, x.serverHome, work)
	env := append(ownEnv(t).Environ(), "AGENTBUS_HOME="+x.serverHome)

	refused := exec.Command(x.bin, "server", "-listen", "127.0.0.1:0")
	refused.Env = env
	out, err := refused.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "is of agentbus 0.7.4: run upgrade075, which comes with this release") || strings.Count(strings.TrimSpace(string(out)), "\n") != 0 {
		t.Fatalf("the server on 0.7.4's folder: %v %q, want one sentence naming the program", err, out)
	}
	tool := filepath.Join(t.TempDir(), "upgrade075")
	if out, err := exec.Command("go", "build", "-o", tool, "../../tools/upgrade075").CombinedOutput(); err != nil {
		t.Fatalf("build the program: %v\n%s", err, out)
	}
	if out, err := exec.Command(tool, x.serverHome).CombinedOutput(); err == nil || !strings.Contains(string(out), fx.Sessions["archived"]) || !strings.Contains(string(out), "-archived-are-removed") {
		t.Fatalf("the upgrade with archived sessions, not told to go on: %v\n%s", err, out)
	}
	if out, err := exec.Command(tool, "-archived-are-removed", x.serverHome).CombinedOutput(); err != nil {
		t.Fatalf("the upgrade: %v\n%s", err, out)
	}

	x.setAgentEnv(`ABTEST_FAKE_STDOUT={"type":"result","session_id":"new","result":"done"}`)
	addr, cmd, done := x.spawnProc(t, "server", []string{"server", "-listen", "127.0.0.1:0"}, env, reListening)
	x.control = &xControl{env: env, cmd: cmd, done: done}
	x.base, x.tok = "http://"+addr, key
	home := t.TempDir()
	if err := os.MkdirAll(stateOf(home), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateOf(home), "folders.json"), []byte(`{"machine":"`+fx.Machine+`","folders":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	x.startRunnerAt(x.base, "box", home, work)

	type row struct {
		Session struct {
			ID, Runner    string
			Removed       *string
			WorkingFolder *struct{ Name, Ref string } `json:"working_folder"`
		}
	}
	read := func(name string) (r row) {
		t.Helper()
		code, raw := x.get("/api/v0/sessions/" + fx.Sessions[name])
		if code != 200 || json.Unmarshal(raw, &r) != nil {
			t.Fatalf("session %s: %d %s", name, code, raw)
		}
		return r
	}
	x.waitFolders(1)
	if s := read("plain").Session; s.Removed != nil || s.Runner != fx.Machine || s.WorkingFolder == nil || s.WorkingFolder.Ref != fx.FolderRef || s.WorkingFolder.Name != filepath.Base(work) {
		t.Errorf("an old session says it works in %+v on %q, want %s on %s", s.WorkingFolder, s.Runner, fx.FolderRef, fx.Machine)
	}
	st := lifeTurn(t, x, fx.Sessions["plain"], fx.Agents["Plain"], "go on")
	x.waitTurnEnd(st.Turn, "completed")

	// The turn that waited in an archived session never runs: control carries
	// the removal out as it starts.
	waitFor(t, "the archived session's turn to be withdrawn", func() bool { return x.turnState(fx.Waits) == queue.TurnCanceled })
	if read("waiting").Session.Removed == nil {
		t.Error("the archived session does not read removed")
	}
	refusesTurns(t, x, fx.Sessions["waiting"], fx.Agents["Plain"])
	waitFor(t, "the machine to be asked once more", func() bool {
		evs := ofKind(lifeEvents(t, x, fx.Sessions["waiting"]), event.FilesRemoved)
		return len(evs) > 0 && evs[len(evs)-1].Removed.Why == event.RemovedSession
	})
	// The one a view hid goes on.
	st = lifeTurn(t, x, fx.Sessions["viewed"], fx.Agents["Plain"], "go on")
	x.waitTurnEnd(st.Turn, "completed")

	// An old agent's key may not remove a session, and the person's may.
	code, raw := x.get("/api/v0/keys/" + fx.Keys["Plain"])
	if code != http.StatusOK || !strings.Contains(string(raw), "removeSession") {
		t.Errorf("an old agent's key: %d %s, want it to forbid removeSession", code, raw)
	}
	lifeRemove(t, x, fx.Sessions["plain"])
}
