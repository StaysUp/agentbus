//go:build integration

package api

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/http/cgi"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/credentials"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/testwait"
)

// gitBackend gives f a real git server at /git/ (git http-backend) with
// o/r.git, a main of one commit, and answers the bare repository.
func gitBackend(t *testing.T, f *fakeService) string {
	t.Helper()
	exe, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Skip("no git here")
	}
	root, home := t.TempDir(), t.TempDir()
	work := t.TempDir()
	intGit(t, work, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(work, "f.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	intGit(t, work, "add", ".")
	intGit(t, work, "commit", "-q", "-m", "one")
	bare := filepath.Join(root, "o", "r.git")
	intGit(t, work, "clone", "-q", "--bare", work, bare)
	intGit(t, bare, "config", "http.receivepack", "true")
	f.mu.Lock()
	f.git = &cgi.Handler{Path: filepath.Join(strings.TrimSpace(string(exe)), "git-http-backend"),
		Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1", "HOME=" + home}, Stderr: io.Discard}
	f.mu.Unlock()
	return bare
}

func intGitTry(t *testing.T, dir string, args ...string) (string, bool) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t",
		"GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	return string(out), err == nil
}

func intGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, ok := intGitTry(t, dir, args...)
	if !ok {
		t.Fatalf("git %v: %s", args, out)
	}
	return strings.TrimSpace(out)
}

// boxClone clones o/r.git through the integration's git form with tok, as
// a turn does, and makes a commit on a new agent/x: it answers the clone
// and the commit's id.
func boxClone(t *testing.T, e *env, tok string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	clone := filepath.Join(dir, "c")
	intGit(t, dir, "-c", "http.extraHeader=Authorization: Bearer "+tok, "clone", "-q", e.srv.URL+"/api/v0/integrations/gh/git/o/r.git", clone)
	intGit(t, clone, "config", "http.extraHeader", "Authorization: Bearer "+tok)
	intGit(t, clone, "checkout", "-q", "-b", "agent/x")
	if err := os.WriteFile(filepath.Join(clone, "a.txt"), []byte("the box's\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	intGit(t, clone, "add", ".")
	intGit(t, clone, "commit", "-q", "-m", "a")
	return clone, intGit(t, clone, "rev-parse", "HEAD")
}

// A push held for a person shows what it does: the repository and the
// update, read from the push before the gate decides (review P2 10). The
// held push never reaches the service.
func TestIntegrationPushApprovalShowsRefs(t *testing.T) {
	e, f := integrationEnvWith(t, time.Hour, func(p *settings.Policy) { p.Ask = []string{"tool:gh_git_push"} })
	gitBackend(t, f)
	if code, raw := with(t, e, token, "POST", "/api/v0/integrations", intBody(f, f.srv.URL)); code != http.StatusCreated {
		t.Fatalf("add: %d %s", code, raw)
	}
	clone, id := boxClone(t, e, mcpWriteTok)
	done := make(chan string, 1)
	go func() {
		out, _ := intGitTry(t, clone, "push", "origin", "agent/x")
		done <- out
	}()
	var evs []event.Event
	testwait.Until(t, "the push is held", func() bool {
		evs = intEvents(t, e, event.ApprovalRequested)
		return len(evs) == 1
	})
	if evs[0].ToolName != "gh_git_push" || !strings.Contains(evs[0].Text, "refs/heads/agent/x") ||
		!strings.Contains(evs[0].Text, "o/r") || !strings.Contains(evs[0].Text, id) {
		t.Fatalf("the approval: %+v", evs)
	}
	if f.gitCalls != 0 {
		t.Fatalf("the held push reached the service %d times", f.gitCalls)
	}
	e.api.changed(event.Event{Kind: event.ApprovalDecided, Session: "s1", Turn: "t_1", Approval: evs[0].Approval, Text: "refused by a person"}, "")
	if out := testwait.Recv(t, "the refused push ends", done); !strings.Contains(out, "remote rejected") || f.gitCalls != 0 {
		t.Fatalf("a refused push: %s; %d pushes reached the service", out, f.gitCalls)
	}
}

// A request started under one integration never sends the secret of
// another (review 2 P1 1): a push held for a person while the integration
// is removed (its mirror with it), its secret set again and the
// integration added at another host, once allowed, is refused at the edge,
// and nothing reaches the service. A push started after the new add takes
// the new secret to the new host, and lands there.
func TestIntegrationHeldRequestNeverTakesANewSecret(t *testing.T) {
	e, f := integrationEnvWith(t, time.Hour, func(p *settings.Policy) { p.Ask = []string{"tool:gh_git_push"} })
	bare := gitBackend(t, f)
	if code, raw := with(t, e, token, "POST", "/api/v0/integrations", intBody(f, f.srv.URL)); code != http.StatusCreated {
		t.Fatalf("add: %d %s", code, raw)
	}
	clone, id := boxClone(t, e, mcpWriteTok)
	done := make(chan string, 1)
	push := func() {
		out, ok := intGitTry(t, clone, "push", "origin", "agent/x")
		if ok {
			out = "pushed " + out
		}
		done <- out
	}
	go push()
	var held []event.Event
	testwait.Until(t, "the push is held", func() bool {
		held = intEvents(t, e, event.ApprovalRequested)
		return len(held) == 1
	})
	if code, raw := with(t, e, token, "DELETE", "/api/v0/integrations/gh", ""); code != http.StatusNoContent {
		t.Fatalf("remove: %d %s", code, raw)
	}
	v, err := credentials.NewValue([]byte(intRotated))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.api.cfg.Secrets.Set(mustSecretName(t, "integration/gh"), v, credentials.Write{Expect: credentials.Expect{None: true}}); err != nil {
		t.Fatal(err)
	}
	other := strings.Replace(f.srv.URL, "127.0.0.1", "localhost", 1)
	if code, raw := with(t, e, token, "POST", "/api/v0/integrations", intBody(f, other)); code != http.StatusCreated {
		t.Fatalf("add again: %d %s", code, raw)
	}
	e.api.changed(event.Event{Kind: event.ApprovalDecided, Session: "s1", Turn: "t_1", Approval: held[0].Approval, Text: "allowed once by a person"}, "")
	got := testwait.Recv(t, "the held push ends", done)
	if strings.HasPrefix(got, "pushed") || len(f.sent()) != 0 {
		t.Fatalf("the held push: %s; sent %d: %v", got, len(f.sent()),
			strings.NewReplacer(intMarked, "[old]", intRotated, "[new]").Replace(strings.Join(f.sent(), " | ")))
	}
	// A push of the new integration takes the new secret to the new host.
	go push()
	testwait.Until(t, "the second push is held", func() bool {
		held = intEvents(t, e, event.ApprovalRequested)
		return len(held) == 2
	})
	e.api.changed(event.Event{Kind: event.ApprovalDecided, Session: "s1", Turn: "t_1", Approval: held[1].Approval, Text: "allowed once by a person"}, "")
	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+intRotated))
	if got := testwait.Recv(t, "the second push ends", done); !strings.HasPrefix(got, "pushed") || len(f.sent()) != 1 ||
		!strings.HasPrefix(f.sent()[0], "localhost:") || !strings.HasSuffix(f.sent()[0], basic) {
		t.Fatalf("the new push: %s; sent %d", got, len(f.sent()))
	}
	if at := intGit(t, bare, "rev-parse", "refs/heads/agent/x"); at != id {
		t.Fatalf("the service's agent/x %s, pushed %s", at, id)
	}
}

// A push the service does not take is recorded as failed, with fixed
// words, never the service's (review 4 P1 3), and with which outcome it
// was (review 5 P2 4): the service answers 200 with a page that is not
// git's, after the pack was sent, so whether it took it is unknown. On
// round 4 it was recorded as clean; on round 5 as rejected.
func TestIntegrationRejectedPushIsRecorded(t *testing.T) {
	e, f := integrationEnvWith(t, time.Hour, func(*settings.Policy) {})
	gitBackend(t, f)
	if code, raw := with(t, e, token, "POST", "/api/v0/integrations", intBody(f, f.srv.URL)); code != http.StatusCreated {
		t.Fatalf("add: %d %s", code, raw)
	}
	clone, _ := boxClone(t, e, mcpWriteTok)
	backend := f.git
	f.mu.Lock()
	f.git = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/git-receive-pack") {
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, "<html>"+intMarked+"</html>")
			return
		}
		backend.ServeHTTP(w, r)
	})
	f.mu.Unlock()
	out, ok := intGitTry(t, clone, "push", "origin", "agent/x")
	const unknown = "whether the remote took the update is not known; fetch to see where the branch is"
	if ok || !strings.Contains(out, unknown) || strings.Contains(out, intMarked) {
		t.Fatalf("the box: %v %s", ok, out)
	}
	var push []event.Event
	for _, ev := range intEvents(t, e, event.IntegrationCompleted) {
		if ev.ToolName == "gh_git_push" {
			push = append(push, ev)
		}
	}
	if len(push) != 1 || push[0].Error != unknown {
		t.Fatalf("recorded: %+v", push)
	}
}

// A push whose secret cannot be read when the pack would go is rejected,
// never unknown: the store says the request never left
// (credentials.ErrNotSent), so nothing moved. The box is told the push was
// not sent, in fixed words that name no secret, and the record adds the
// secret's. The secret's file turns unreadable once the
// service has advertised its refs for the push, so the push's own POST is
// the first request whose secret read fails.
func TestIntegrationPushWithUnreadableSecretIsRejected(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a file of mode 0")
	}
	e, f := integrationEnvWith(t, time.Hour, func(*settings.Policy) {})
	gitBackend(t, f)
	if code, raw := with(t, e, token, "POST", "/api/v0/integrations", intBody(f, f.srv.URL)); code != http.StatusCreated {
		t.Fatalf("add: %d %s", code, raw)
	}
	clone, _ := boxClone(t, e, mcpWriteTok)
	file := filepath.Join(e.api.cfg.Secrets.(*credentials.Files).Dir, "integration.gh.json")
	if _, err := os.Stat(file); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(file, 0o600) })
	backend := f.git
	f.mu.Lock()
	f.git = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Query().Get("service") == "git-receive-pack" {
			os.Chmod(file, 0)
		}
		backend.ServeHTTP(w, r)
	})
	f.mu.Unlock()
	out, ok := intGitTry(t, clone, "push", "origin", "agent/x")
	const notSent = "the push was not sent, so nothing moved"
	if ok || !strings.Contains(out, "[remote rejected] agent/x -> agent/x ("+notSent+")") || strings.Contains(out, intMarked) || len(f.sent()) != 0 {
		t.Fatalf("the box: %v %s (%d pushes reached the service)", ok, out, len(f.sent()))
	}
	var push []event.Event
	for _, ev := range intEvents(t, e, event.IntegrationCompleted) {
		if ev.ToolName == "gh_git_push" {
			push = append(push, ev)
		}
	}
	if len(push) != 1 || push[0].Error != notSent+": the secret integration/gh could not be used" {
		t.Fatalf("recorded: %+v", push)
	}
}

// A push refused at the held-push cap leaves a call record, with fixed
// words, as the edge's other refusals do (review 7, P3): eight pushes wait
// for a person, a ninth is refused and recorded. On round 7 it was marked
// as having reached the rules' decision, which records a call itself, so
// it left none (gitmirror.go:418).
func TestIntegrationHeldCapIsRecorded(t *testing.T) {
	e, f := integrationEnvWith(t, time.Hour, func(p *settings.Policy) { p.Ask = []string{"tool:gh_git_push"} })
	gitBackend(t, f)
	if code, raw := with(t, e, token, "POST", "/api/v0/integrations", intBody(f, f.srv.URL)); code != http.StatusCreated {
		t.Fatalf("add: %d %s", code, raw)
	}
	clone, _ := boxClone(t, e, mcpWriteTok)
	const held = "as many pushes of this integration wait for a decision as AgentBus holds (8); push again once one is decided"
	var done []chan string
	for i := range 8 {
		ch := make(chan string, 1)
		done = append(done, ch)
		go func() {
			out, _ := intGitTry(t, clone, "push", "origin", "agent/x:refs/heads/agent/h"+strconv.Itoa(i))
			ch <- out
		}()
		testwait.Until(t, "the push is held", func() bool { return len(intEvents(t, e, event.ApprovalRequested)) == i+1 })
	}
	// Each held push is refused before the server closes, whatever fails.
	t.Cleanup(func() {
		for _, ev := range intEvents(t, e, event.ApprovalRequested) {
			e.api.changed(event.Event{Kind: event.ApprovalDecided, Session: "s1", Turn: "t_1", Approval: ev.Approval, Text: "refused by a person"}, "")
		}
		for _, ch := range done {
			testwait.Recv(t, "a held push ends", ch)
		}
	})
	out, ok := intGitTry(t, clone, "push", "origin", "agent/x:refs/heads/agent/h8")
	if ok || !strings.Contains(out, held) {
		t.Fatalf("the ninth push: %v %s", ok, out)
	}
	var refused []event.Event
	for _, ev := range intEvents(t, e, event.IntegrationCompleted) {
		if ev.ToolName == "gh_git_push" {
			refused = append(refused, ev)
		}
	}
	if len(refused) != 1 || refused[0].Error != held {
		t.Fatalf("recorded: %+v", refused)
	}
}
