//go:build integration

package releasecheck

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/staysup/agentbus/api"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/testwait"
)

// fakeAgentbus is agentbus up as agenttest.py sees it: the token, then it
// lives until down stops it or the test closes the pipe AGENTTEST_LIVE.
const fakeAgentbus = `#!/bin/sh
set -e
umask 077
echo k-fake >"$AGENTBUS_HOME/token"
read -r line <"$AGENTTEST_LIVE" || true
`

// fakeLsof puts an lsof on PATH that answers the one call agenttest.py up
// makes, for port, with code (0: in use, 1: free), and records it in
// dir/lsof. Calls with other arguments exit with status 2.
func fakeLsof(t *testing.T, dir, port string, code int) string {
	t.Helper()
	bin := filepath.Join(dir, "bin")
	write(t, filepath.Join(bin, "lsof"), `#!/bin/sh
case "$*" in
"-nP -iTCP:`+port+` -sTCP:LISTEN")
	echo "$*" >>"`+dir+`/lsof"
	exit `+strconv.Itoa(code)+`
	;;
*) echo "fake lsof: $*" >&2; exit 2 ;;
esac
`)
	if err := os.Chmod(filepath.Join(bin, "lsof"), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// fakeAPI is the part of the API agenttest.py up and agents call. It answers
// only a request with the fake's token, and keeps every create's body.
type fakeAPI struct {
	mu   sync.Mutex
	made []map[string]any
}

func (a *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer k-fake" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /api/v0/agents":
		list := []map[string]any{}
		for i, b := range a.made {
			list = append(list, map[string]any{"id": "a" + strconv.Itoa(i+1), "name": b["name"], "harness": b["harness"], "model": b["model"]})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"agents": list})
	case "GET /api/v0/harnesses":
		_, _ = w.Write([]byte(`{"harnesses":[]}`))
	case "POST /api/v0/agents":
		var b map[string]any
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		a.made = append(a.made, b)
		_ = json.NewEncoder(w).Encode(map[string]any{"agent": map[string]any{"id": "a" + strconv.Itoa(len(a.made))}})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// upRun is one agenttest.py up that startUp started.
type upRun struct {
	dir, data, port, script string
	env                     []string
	out                     *strings.Builder // up's output, whole once done has sent
	done                    chan error       // up's exit
}

// call runs agenttest.py with args in up's environment.
func (u *upRun) call(args ...string) ([]byte, error) {
	cmd := exec.Command("python3", append([]string{u.script}, args...)...)
	cmd.Env = u.env
	return cmd.CombinedOutput()
}

// startUp starts agenttest.py up with the script fake as agentbus, h serving
// the port from the start to the test's end, and lsof answering with lsofCode.
func startUp(t *testing.T, fake string, lsofCode int, h http.Handler) *upRun {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not installed")
	}
	dir := t.TempDir()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { srv.Close() })
	_, port, _ := net.SplitHostPort(l.Addr().String())
	bin := fakeLsof(t, dir, port, lsofCode)
	ab := filepath.Join(dir, "agentbus")
	write(t, ab, fake)
	if err := os.Chmod(ab, 0o755); err != nil {
		t.Fatal(err)
	}
	pipe := filepath.Join(dir, "live")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	live, err := os.OpenFile(pipe, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { live.Close() })
	u := &upRun{dir: dir, data: filepath.Join(dir, "data"), port: port, script: script(t, "agenttest/agenttest.py"),
		out: &strings.Builder{}, done: make(chan error, 1)}
	u.env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"no_proxy=127.0.0.1", "AGENTTEST_LIVE="+pipe)
	up := exec.Command("python3", u.script, "up", "-agentbus", ab, "-dir", u.data, "-port", port)
	up.Env = u.env
	up.Stdout, up.Stderr = u.out, u.out
	if err := up.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // the fake that up started, once up wrote its pid
		if _, err := os.Stat(filepath.Join(u.data, "up.pid")); err != nil {
			return
		}
		if b, err := u.call("down", "-dir", u.data); err != nil {
			t.Errorf("down: %v\n%s", err, b)
		}
	})
	go func() { u.done <- up.Wait() }()
	t.Cleanup(func() { _ = up.Process.Kill() }) // up itself, if a failed test left it running
	return u
}

// lsofCalls is what the fake lsof recorded.
func (u *upRun) lsofCalls(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(u.dir, "lsof"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

// agenttest.py up and agents -with-codex on 0.6.16: up waited for a
// permissions.toml no new data folder has, and both creates sent no mode,
// which the API refuses (CodeRabbit on #381, 2026-12-10).
func TestAgenttestUpSavesItsAgents(t *testing.T) {
	api := &fakeAPI{}
	u := startUp(t, fakeAgentbus, 1, api)
	if err := testwait.Recv(t, "up to end", u.done); err != nil {
		t.Fatalf("up: %v\n%s", err, u.out.String())
	}
	if b, err := u.call("agents", "-dir", u.data, "-with-codex"); err != nil {
		t.Fatalf("agents -with-codex: %v\n%s", err, b)
	}
	if got, want := u.lsofCalls(t), "-nP -iTCP:"+u.port+" -sTCP:LISTEN\n"; got != want {
		t.Errorf("lsof calls %q, want %q", got, want)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	want := []map[string]any{
		{"mode": settings.ModeDirect, "name": "Claude Haiku", "harness": "claude", "access": "subscription", "model": "haiku"},
		{"mode": settings.ModeDirect, "name": "Codex", "harness": "codex", "access": "subscription"},
	}
	if !reflect.DeepEqual(api.made, want) {
		t.Errorf("saved %v, want %v", api.made, want)
	}
}

// up refuses a port that lsof lists as listening, before it makes the data
// folder or starts agentbus.
func TestAgenttestUpRefusesABusyPort(t *testing.T) {
	u := startUp(t, fakeAgentbus, 0, &fakeAPI{})
	err := testwait.Recv(t, "up to end", u.done)
	if err == nil || !strings.Contains(u.out.String(), "port "+u.port+" is in use") {
		t.Fatalf("up: %v, want it to refuse port %s\n%s", err, u.port, u.out.String())
	}
	if got, want := u.lsofCalls(t), "-nP -iTCP:"+u.port+" -sTCP:LISTEN\n"; got != want {
		t.Errorf("lsof calls %q, want %q", got, want)
	}
	if _, err := os.Stat(u.data); !os.IsNotExist(err) {
		t.Errorf("up made the data folder %s (%v), so it went on to start agentbus", u.data, err)
	}
}

// fakeRunAPI is the part of the API agenttest.py run calls up to its test
// turn. It reads each create's body as the API does: strictly, into the API's
// own request types, so a field the API no longer takes is a 400 here too. A
// session made from a folder answers 202 with the folder check the first
// time, and 201 with the session when the same request comes again.
type fakeRunAPI struct {
	mu       sync.Mutex
	sessions []api.SessionRequest
	turns    []api.TurnRequest
}

func (a *fakeRunAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer k-fake" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	strict := func(v any) bool {
		d := json.NewDecoder(r.Body)
		d.DisallowUnknownFields()
		if err := d.Decode(v); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
			return false
		}
		return true
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /api/v0/agents":
		_ = json.NewEncoder(w).Encode(map[string]any{"agents": []map[string]any{
			{"id": "ag_seed", "name": "Claude Haiku", "harness": "claude", "model": "haiku"}}})
	case "POST /api/v0/sessions":
		var b api.SessionRequest
		if !strict(&b) {
			return
		}
		a.sessions = append(a.sessions, b)
		if len(a.sessions) == 1 {
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "ma_1", "kind": "folder.check", "state": "queued"})
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"session": "ses_1", "workspace": "ws_1"})
	case "POST /api/v0/turns":
		var b api.TurnRequest
		if !strict(&b) {
			return
		}
		a.turns = append(a.turns, b)
		if b.Agent != "" && b.Agent != "ag_seed" { // a session has one agent, as the API holds it
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "this session's agent is ag_seed"})
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{"session": b.Session, "turn": "t_" + strconv.Itoa(len(a.turns)), "state": "working"})
	case "GET /api/v0/turns/t_1":
		_ = json.NewEncoder(w).Encode(map[string]any{"turn": map[string]any{"id": "t_1", "state": "completed"}})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// agenttest.py run on 0.6.16: its first seed turn sent folder and no session,
// which POST /api/v0/turns refuses with 400 (#515, point 1). The seed now
// makes the session first, on the seed agent, from the run's folder, and
// sends the same request again while the folder check runs. The test stops
// looking once run asks its test turn, which the fake refuses with 409 as the
// API does: a session has one agent (#515, point 2, not fixed here).
func TestAgenttestRunSeedsInASession(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not installed")
	}
	fake := &fakeRunAPI{}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: fake}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { srv.Close() })
	_, port, _ := net.SplitHostPort(l.Addr().String())
	data := filepath.Join(t.TempDir(), "data")
	write(t, filepath.Join(data, "home", "port"), port)
	write(t, filepath.Join(data, "home", "token"), "k-fake\n")
	cmd := exec.Command("python3", script(t, "agenttest/agenttest.py"), "run", "-dir", data, "claude", "sonnet", "1", "t1")
	cmd.Env = append(os.Environ(), "no_proxy=127.0.0.1")
	out, _ := cmd.CombinedOutput() // run itself stops later, past what this test reads

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.sessions) != 2 {
		t.Fatalf("POST /api/v0/sessions came %d times, want 2 (202 with the folder check, then 201)\n%s", len(fake.sessions), out)
	}
	first, again := fake.sessions[0], fake.sessions[1]
	folder := filepath.Join(data, "runs", "t1", "folder")
	if first.Agent != "ag_seed" || first.Folder != folder || first.Workspace != nil {
		t.Errorf("session request %+v, want agent ag_seed and folder %s, no workspace", first, folder)
	}
	if first.IdempotencyKey == "" || !reflect.DeepEqual(first, again) {
		t.Errorf("the session request was not sent again as it was: %+v, then %+v", first, again)
	}
	if len(fake.turns) < 2 {
		t.Fatalf("POST /api/v0/turns came %d times, want the seed turn and the test turn\n%s", len(fake.turns), out)
	}
	seed := fake.turns[0]
	if seed.Session != "ses_1" || seed.Agent != "ag_seed" || seed.Model != "haiku" || !strings.HasPrefix(seed.Prompt, "Add a function add(a, b)") {
		t.Errorf("seed turn %+v, want session ses_1 on ag_seed with model haiku", seed)
	}
	if test := fake.turns[1]; test.Session != "ses_1" || test.Prompt != "Ask another agent to review your last turn." {
		t.Errorf("test turn %+v, want task 1's prompt in session ses_1", test)
	}
}
