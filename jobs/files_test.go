package jobs

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/staysup/agentbus/agentrow"
	"github.com/staysup/agentbus/agents"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/filestore"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/homefiles"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/settings"
)

// filesEnv is a control with a file store, one agent and a runner.
type filesEnv struct {
	t     *testing.T
	srv   *httptest.Server
	q     *queue.Queue
	dir   string // the store's folder
	store filestore.Store
	saved *agents.Store
	agent agents.Agent
	token string
	logs  *bytes.Buffer
}

func newFilesEnv(t *testing.T) *filesEnv {
	t.Helper()
	q, err := openQueue(filepath.Join(t.TempDir(), "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	db, err := settings.OpenDB(filepath.Join(t.TempDir(), settings.DBFile), nil)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := agents.Open(q, event.Owner{Kind: event.OwnerPerson, ID: "o_test"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	e := &filesEnv{t: t, q: q, dir: t.TempDir(), saved: saved, logs: &bytes.Buffer{}}
	root, err := os.OpenRoot(e.dir)
	if err != nil {
		t.Fatal(err)
	}
	e.store = filestore.NewDisk(root)
	if e.agent, err = saved.Create(agents.Fields{Mode: settings.ModeDirect, Name: "Builder", Harness: "claude", Access: agents.Subscription}); err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Queue: q, TurnKeys: TurnKeysOf(mainTok), EnrollToken: enrollTok, Settings: db, Agents: saved, Files: e.store})
	if err != nil {
		t.Fatal(err)
	}
	e.srv = httptest.NewServer(s)
	t.Cleanup(func() { e.srv.Close(); q.Close(); db.Close(); root.Close() })
	e.token = enroll(t, e.srv, 8).Token
	return e
}

// give keeps text and names it as the agent's file at path.
func (e *filesEnv) give(path, text string) homefiles.File {
	e.t.Helper()
	f := homefiles.FileOf([]byte(text))
	if err := e.store.Put(context.Background(), f.Hash, strings.NewReader(text)); err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.saved.As(nil, nil).SetFile(e.agent.ID, path, f, agentrow.Any); err != nil {
		e.t.Fatal(err)
	}
	return f
}

// take takes a new turn of the agent, and start starts it.
func (e *filesEnv) take() string {
	e.t.Helper()
	makeJob(e.t, e.q, queue.Spec{Harness: "claude", AgentID: e.agent.ID, Access: agents.Subscription, AgentHome: queue.HomeAgent, AgentLogin: harness.AgentLoginMachine, AgentBox: "none", Folder: "/x", Prompt: "one"})
	var taken TakenWork
	if code := send(e.t, e.srv, e.token, "POST", "/api/v0/runner/take", TakeRequest{Protocol: ProtocolVersion, Lane: queue.LaneInteractive}, &taken); code != 200 || taken.Attempt == nil {
		e.t.Fatalf("take: %d", code)
	}
	return taken.Attempt.ID
}

func (e *filesEnv) start(attempt string, protocol int) AttemptStarted {
	e.t.Helper()
	var st AttemptStarted
	if code := send(e.t, e.srv, e.token, "POST", "/api/v0/runner/attempts/"+attempt+"/start", AttemptCall{Number: 1, Protocol: protocol}, &st); code != 200 || st.Agent == nil {
		e.t.Fatalf("start: %d %+v", code, st)
	}
	return st
}

// ask is a runner's fetch: its status and what came.
func (e *filesEnv) ask(token, attempt string, number int, hash string) (int, string) {
	e.t.Helper()
	body := strings.NewReader(`{"number":` + string(rune('0'+number)) + `,"hash":"` + hash + `"}`)
	req, err := http.NewRequest("POST", e.srv.URL+"/api/v0/runner/attempts/"+attempt+"/file", body)
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	return resp.StatusCode, string(b)
}

// A runner is given the bytes of the files its own attempt's start named, and of
// no other: one control holds for another agent's, one it does not hold and one
// that is no hash are refused in the same words. So is every hash before the
// start, and another runner's.
func TestARunnerGetsOnlyItsTurnsFiles(t *testing.T) {
	e := newFilesEnv(t)
	f := e.give("skills/a/logo.png", "\x00\xff\x00")
	at := e.take()
	if code, _ := e.ask(e.token, at, 1, f.Hash); code != http.StatusForbidden {
		t.Errorf("before the start: %d", code)
	}
	st := e.start(at, ProtocolVersion)
	if st.Signin != "" || !reflect.DeepEqual(st.Agent.Files, map[string]homefiles.File{"skills/a/logo.png": f}) {
		t.Fatalf("the start: %q %v", st.Signin, st.Agent.Files)
	}
	if code, b := e.ask(e.token, at, 1, f.Hash); code != 200 || b != "\x00\xff\x00" {
		t.Errorf("its own file: %d %q", code, b)
	}
	held := homefiles.FileOf([]byte("another's"))
	if err := e.store.Put(context.Background(), held.Hash, strings.NewReader("another's")); err != nil {
		t.Fatal(err)
	}
	_, want := e.ask(e.token, at, 1, strings.Repeat("0", 64))
	if !strings.Contains(want, NotItsFile) {
		t.Fatalf("a hash nobody holds: %q", want)
	}
	for _, h := range []string{held.Hash, "../" + f.Hash, "", strings.ToUpper(f.Hash)} {
		if code, b := e.ask(e.token, at, 1, h); code != http.StatusForbidden || b != want {
			t.Errorf("%q: %d %q, want 403 %q", h, code, b, want)
		}
	}
	if code, _ := e.ask(e.token, at, 2, f.Hash); code != http.StatusConflict {
		t.Errorf("another number: %d", code)
	}
	if code, _ := e.ask(enrollOther(t, e.srv, 1).Token, at, 1, f.Hash); code != http.StatusNotFound {
		t.Errorf("another runner: %d", code)
	}
}

// An edit of the agent after the turn's start changes neither what the start sent
// again names nor what its runner may fetch. The next turn has the edit.
func TestATurnKeepsTheFilesItStartedWith(t *testing.T) {
	e := newFilesEnv(t)
	v1 := e.give("CLAUDE.md", "v1")
	at := e.take()
	e.start(at, ProtocolVersion)
	v2 := e.give("CLAUDE.md", "v2")
	if st := e.start(at, ProtocolVersion); st.Agent.Files["CLAUDE.md"] != v1 {
		t.Errorf("the start sent again: %v", st.Agent.Files)
	}
	if code, b := e.ask(e.token, at, 1, v1.Hash); code != 200 || b != "v1" {
		t.Errorf("what it started with: %d %q", code, b)
	}
	if code, _ := e.ask(e.token, at, 1, v2.Hash); code != http.StatusForbidden {
		t.Errorf("the later one: %d", code)
	}
	if st := e.start(e.take(), ProtocolVersion); st.Agent.Files["CLAUDE.md"] != v2 {
		t.Errorf("the next turn: %v", st.Agent.Files)
	}
}

// An attempt has one list of files from its first start, none as well: a start sent
// again after the agent lost its file names it still, and one sent again after an
// agent with none got a file names none.
func TestAStartSentAgainHasTheSameFiles(t *testing.T) {
	e := newFilesEnv(t)
	none := e.take()
	e.start(none, ProtocolVersion)
	f := e.give("CLAUDE.md", "v1")
	if st := e.start(none, ProtocolVersion); len(st.Agent.Files) != 0 {
		t.Errorf("it started with none, and sent again names %v", st.Agent.Files)
	}
	if code, _ := e.ask(e.token, none, 1, f.Hash); code != http.StatusForbidden {
		t.Errorf("the file it did not start with: %d", code)
	}
	one := e.take()
	e.start(one, ProtocolVersion)
	if _, err := e.saved.As(nil, nil).RemoveFile(e.agent.ID, "CLAUDE.md", agentrow.Any); err != nil {
		t.Fatal(err)
	}
	if st := e.start(one, ProtocolVersion); !reflect.DeepEqual(st.Agent.Files, map[string]homefiles.File{"CLAUDE.md": f}) {
		t.Errorf("it started with one, and sent again names %v", st.Agent.Files)
	}
	if code, b := e.ask(e.token, one, 1, f.Hash); code != 200 || b != "v1" {
		t.Errorf("the file it started with: %d %q", code, b)
	}
}

// A turn whose agent was removed does not start, also when its start is sent again: the
// answer says why, and names no file.
func TestATurnOfARemovedAgentDoesNotStart(t *testing.T) {
	e := newFilesEnv(t)
	e.give("CLAUDE.md", "v1")
	started, taken := e.take(), e.take()
	if st := e.start(started, ProtocolVersion); st.Signin != "" || len(st.Agent.Files) != 1 {
		t.Fatalf("before the removal: %q, %+v", st.Signin, st.Agent)
	}
	if err := e.saved.As(nil, nil).Remove(e.agent.ID); err != nil {
		t.Fatal(err)
	}
	for what, at := range map[string]string{"a start sent again": started, "a first start": taken} {
		var st AttemptStarted
		code := send(t, e.srv, e.token, "POST", "/api/v0/runner/attempts/"+at+"/start", AttemptCall{Number: 1, Protocol: ProtocolVersion}, &st)
		if code != 200 || !strings.Contains(st.Signin, "agent was removed") || st.Agent != nil {
			t.Errorf("%s: %d %q, %+v", what, code, st.Signin, st.Agent)
		}
	}
}

// A file the store holds damaged, or holds no more, is 410, in words that name
// neither its hash nor its path, and never its bytes.
func TestADamagedFileIsNotGiven(t *testing.T) {
	e := newFilesEnv(t)
	f := e.give("CLAUDE.md", "the text")
	at := e.take()
	e.start(at, ProtocolVersion)
	p := filepath.Join(e.dir, f.Hash[:2], f.Hash)
	if err := os.WriteFile(p, []byte("the tex"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, what := range []string{"damaged", "gone"} {
		code, b := e.ask(e.token, at, 1, f.Hash)
		if code != http.StatusGone || !strings.Contains(b, NotWhole) || strings.Contains(b, f.Hash) || strings.Contains(b, "CLAUDE.md") {
			t.Errorf("%s: %d %q", what, code, b)
		}
		if err := os.Rename(p, p+".away"); what == "damaged" && err != nil {
			t.Fatal(err)
		}
	}
}

// A runner older than the protocol that fetches files is not given a turn of an
// agent that has some: the turn ends saying to update AgentBus there. One of an
// agent with none still runs on it.
func TestAnOlderRunnerRunsNoTurnWithFiles(t *testing.T) {
	e := newFilesEnv(t)
	if st := e.start(e.take(), 28); st.Signin != "" {
		t.Errorf("no files, a runner of 28: %q", st.Signin)
	}
	e.give("CLAUDE.md", "rules")
	for _, protocol := range []int{27, 28} {
		if st := e.start(e.take(), protocol); st.Signin != OlderFiles("r") || st.Agent.Files != nil {
			t.Errorf("a runner of %d: %q, files %v", protocol, st.Signin, st.Agent.Files)
		}
	}
	if st := e.start(e.take(), 26); st.Signin != OlderBuilds("r") {
		t.Errorf("a runner of 26: %q", st.Signin)
	}
}
