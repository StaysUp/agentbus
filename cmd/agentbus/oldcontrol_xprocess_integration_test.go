//go:build integration

package main

// A machine on a newer AgentBus than control, across processes: agentbus join,
// a saved runner's start, and a runner left up while control goes back. The
// older control is control behind a door that answers as the published 0.7.7
// did (2026-12-30).

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/staysup/agentbus/jobs"
)

// oldDoor stands before control. While old is set it refuses the calls that
// name a runner protocol, a join, a runner's beat and its takes, as 0.7.7
// refuses a newer runner's, and hands on every other, as 0.7.7 takes those.
type oldDoor struct {
	*httptest.Server
	old     atomic.Bool
	refused atomic.Int32
}

func newOldDoor(t *testing.T, control string) *oldDoor {
	t.Helper()
	u, err := url.Parse(control)
	if err != nil {
		t.Fatal(err)
	}
	d := &oldDoor{}
	pass := &httputil.ReverseProxy{
		Rewrite:      func(r *httputil.ProxyRequest) { r.SetURL(u) }, // control's own Host too, which it checks
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) { w.WriteHeader(http.StatusBadGateway) },
	}
	d.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !d.old.Load() {
			pass.ServeHTTP(w, r)
			return
		}
		switch r.URL.Path {
		case "/docs/llms.txt":
			io.WriteString(w, "# AgentBus 0.7.7: the guide\n\nThis guide is for an agent")
		case "/api/v0/runner/join": // no route of it: it asks for a token first
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "a valid bearer token is required"})
		case "/api/v0/runner/heartbeat", "/api/v0/runner/take":
			d.refused.Add(1)
			w.Header().Set(jobs.ReplyHeader, jobs.ReplyControl)
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(jobs.JobError{Error: "this runner speaks another runner protocol than control (26): run the same agentbus release on both"})
		default:
			pass.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(d.Close)
	return d
}

// goBack makes control the older one, as its restart does: calls under way end.
func (d *oldDoor) goBack() {
	d.old.Store(true)
	d.CloseClientConnections()
}

func TestXProcANewerMachineIsToldThatControlIsOlder(t *testing.T) {
	t.Parallel()
	x := startServerEnv(t, nil, "claude")
	door := newOldDoor(t, x.base)
	door.old.Store(true)
	line := "control at " + door.URL + " is AgentBus 0.7.7, older than this AgentBus: upgrade control first"

	// agentbus join.
	home, folder := t.TempDir(), t.TempDir()
	join := exec.Command(x.bin, "join", door.URL, "-name", "box")
	join.Env = append(ownEnv(t).Environ(), runnerFolderEnv(home), joinCodeEnv+"="+joinCodeOf(t, x, ""))
	out, err := join.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "agentbus join: "+line+". Then run agentbus join again\n") {
		t.Fatalf("agentbus join: %v\n%s", err, out)
	}

	// A saved runner's start: it says so, waits, and runs once control fits.
	hold := filepath.Join(t.TempDir(), "go")
	signInRunner(t, x.base, x.tok, home, "box")
	env := append(append(ownEnv(t).Environ(), runnerFolderEnv(home), "ABTEST_FAKE_AGENT=1", "ABTEST_FAKE_WAIT="+hold, "ABTEST_FAKE_WAIT_PROMPT=held",
		`ABTEST_FAKE_STDOUT={"type":"result","session_id":"s1","result":"done"}`, "PATH="+fakeAgentDir(t)+string(os.PathListSeparator)+os.Getenv("PATH")), x.agentEnv...)
	x.spawnProc(t, "runner:box", []string{"runner", "-server", door.URL, "-name", "box", "-folder", folder}, env,
		regexp.MustCompile(`(`+regexp.QuoteMeta(line)+`\. This runner waits, and goes on by itself then)`))
	n := door.refused.Load()
	waitFor(t, "the waiting runner to try again", func() bool { return door.refused.Load() > n })
	door.old.Store(false)
	x.waitFolders(1)
	said := func() int { return strings.Count(x.logText(), line) }
	if said() != 1 {
		t.Fatalf("the start said it %d times:\n%s", said(), x.logText())
	}

	// Left up while control goes back, with a turn running: the turn ends well,
	// the next one waits, and runs once control is updated.
	f := x.folders()[0]
	ask := func(prompt string) string {
		t.Helper()
		code, st := x.startTurnX(map[string]any{"agent": "claude", "folder_ref": f.Ref, "machine": f.Machine, "prompt": prompt})
		if code/100 != 2 || st.Turn == "" {
			t.Fatalf("start %s: %d %+v", prompt, code, st)
		}
		return st.Turn
	}
	held := ask("held")
	waitFor(t, "the held turn to run", func() bool { return x.turnState(held) == "working" })
	door.goBack()
	n = door.refused.Load()
	waitFor(t, "the runner's calls to be refused again and again", func() bool { return door.refused.Load() > n+6 })
	next := ask("next")
	if err := os.WriteFile(hold, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	x.waitTurnEnd(held, "completed")
	n = door.refused.Load()
	waitFor(t, "more takes to be refused", func() bool { return door.refused.Load() > n+2 })
	if s := x.turnState(next); s != "submitted" {
		t.Errorf("the next turn is %s while control is older, want submitted", s)
	}
	if said() != 2 {
		t.Errorf("the runner left up said it %d times, want once:\n%s", said()-1, x.logText())
	}
	door.old.Store(false)
	x.waitTurnEnd(next, "completed")
	if said() != 2 {
		t.Errorf("it was said again once control fit:\n%s", x.logText())
	}
}
