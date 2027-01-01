package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/folders"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/queue/queuetest"
	"github.com/staysup/agentbus/runner"
)

// syncBuf is a buffer two goroutines share.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// loginControl is a control's runner protocol, on a queue of its own.
func loginControl(t *testing.T) (*httptest.Server, *jobs.Server, *queue.Queue) {
	t.Helper()
	q, err := queuetest.Open(filepath.Join(t.TempDir(), "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	js, err := jobs.New(jobs.Config{Queue: q, TurnKeys: jobs.TurnKeysOf("abm_main"), EnrollToken: "abe_enroll"})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(js)
	t.Cleanup(func() { srv.Close(); q.Close() })
	return srv, js, q
}

func testDeps(srv *httptest.Server, ctx context.Context) loginDeps {
	return loginDeps{http: srv.Client(), self: "/opt/agentbus/agentbus", poll: 20 * time.Millisecond,
		caps: func() *queue.Capabilities {
			return &queue.Capabilities{OS: "linux"}
		},
		signals: func(context.Context) (context.Context, context.CancelFunc) { return context.WithCancel(ctx) }}
}

var shownCode = regexp.MustCompile(`\n    ([A-Z]{4}-[A-Z]{4})\n`)

// waitCode waits for agentbus login to show its code.
func waitCode(t *testing.T, out *syncBuf) string {
	t.Helper()
	var m []string
	waitFor(t, "agentbus login to show its code", func() bool {
		m = shownCode.FindStringSubmatch(out.String())
		return m != nil
	})
	return m[1]
}

// What agentbus login refuses before it asks control anything.
func TestLoginRefusesLines(t *testing.T) {
	t.Parallel()
	srv, _, q := loginControl(t)
	for _, c := range []struct {
		args []string
		home string
		want string
	}{
		{nil, t.TempDir(), "needs control's address"},
		{[]string{"-name", "x"}, t.TempDir(), "needs control's address"},
		{[]string{"ftp://x"}, t.TempDir(), "-server must be the server's URL"},
		{[]string{srv.URL, "-server", "http://y"}, t.TempDir(), "first argument"},
		{[]string{srv.URL, "-enroll-token-file", "/x"}, t.TempDir(), "needs none"},
	} {
		var b bytes.Buffer
		if code := runLogin(c.args, c.home, &b, &b, testDeps(srv, context.Background())); code == 0 ||
			!strings.Contains(b.String(), c.want) {
			t.Errorf("%v: exit %d, %q; want %q", c.args, code, b.String(), c.want)
		}
	}
	if pend, _ := q.PendingLogins(queue.DefaultTeam); len(pend) != 0 {
		t.Fatalf("asked control: %v", pend)
	}
}

// tokenLog is a transport that keeps the Authorization header of every
// request it carries.
type tokenLog struct {
	mu   sync.Mutex
	auth []string
	next http.RoundTripper
}

func (l *tokenLog) RoundTrip(r *http.Request) (*http.Response, error) {
	l.mu.Lock()
	l.auth = append(l.auth, r.Header.Get("Authorization"))
	l.mu.Unlock()
	return l.next.RoundTrip(r)
}

// signInRunner signs a machine with runner folder home in to the control at
// base, as agentbus login and the person on the Machines page do together:
// the sign-in, its approval with the main token, and the identity saved in
// home's state folder.
func signInRunner(t *testing.T, base, mainToken, home, name string) {
	t.Helper()
	send := func(method, path, tok string, body, out any) {
		t.Helper()
		var rd *strings.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = strings.NewReader(string(b))
		} else {
			rd = strings.NewReader("")
		}
		req, _ := http.NewRequest(method, base+path, rd)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			t.Fatalf("%s %s: HTTP %d", method, path, resp.StatusCode)
		}
		if out != nil {
			if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
				t.Fatalf("%s %s: %v", method, path, err)
			}
		}
	}
	// As agentbus join does: the request names the machine's id, kept in
	// the runner's state folder, where the runner reads it.
	if err := os.MkdirAll(stateOf(home), 0o700); err != nil {
		t.Fatal(err)
	}
	fr, err := folders.Open(filepath.Join(stateOf(home), "folders.json"))
	if err != nil {
		t.Fatal(err)
	}
	var started jobs.LoginStarted
	send("POST", "/api/v0/runner/login", "", jobs.EnrollRequest{Name: name, Capacity: 1, Protocol: jobs.ProtocolVersion,
		Capabilities: &queue.Capabilities{Machine: fr.Machine()}}, &started)
	send("POST", "/api/v0/runners/pending/"+started.Login+"/approve", mainToken, map[string]string{"code": started.Code}, nil)
	var st jobs.LoginState
	send("GET", "/api/v0/runner/login", started.Token, nil, &st)
	if st.State != queue.LoginApproved || st.Runner == nil {
		t.Fatalf("sign-in of %s: %+v", name, st)
	}
	if err := runner.SaveIdentity(filepath.Join(stateOf(home), runnerState), *st.Runner, started.Token, st.Heartbeat, st.Lease); err != nil {
		t.Fatal(err)
	}
}

// agentbus join is the documented name (0.6.11) and agentbus login its name
// before: both run the same command, with the same answers. Each line here
// stops before anything is sent: no address, or a runner folder that is not
// an absolute path.
func TestJoinAndLoginAreOne(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		args []string
		home string
		code int
		want string
	}{
		{nil, t.TempDir(), 2, "agentbus join needs control's address, such as agentbus join http://"},
		{[]string{"http://127.0.0.1:1"}, "runner", 1, "AGENTBUS_RUNNER_HOME must be an absolute path"},
	} {
		var got []string
		for _, name := range []string{"join", "login"} {
			env := func(k string) string {
				if k == runnerHomeEnv {
					return c.home
				}
				return ""
			}
			var b bytes.Buffer
			code := run(append([]string{name}, c.args...), env, &b, &b)
			if code != c.code || !strings.Contains(b.String(), c.want) {
				t.Errorf("agentbus %s %v: exit %d, %q; want %d and %q", name, c.args, code, b.String(), c.code, c.want)
			}
			got = append(got, b.String())
		}
		if got[0] != got[1] {
			t.Errorf("join and login answer differently:\n%s\n%s", got[0], got[1])
		}
	}
}

// onDelete is a transport that calls f before it carries a DELETE.
type onDelete struct {
	f    func()
	next http.RoundTripper
}

func (o onDelete) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == "DELETE" {
		o.f()
	}
	return o.next.RoundTrip(r)
}

// Ctrl-C while agentbus join waits: it says it stopped waiting at once,
// before it tells control, and control lists the request no more.
func TestJoinStoppedWithdrawsItsRequest(t *testing.T) {
	t.Parallel()
	srv, _, q := loginControl(t)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	var out syncBuf
	said := make(chan bool, 1)
	d := testDeps(srv, ctx)
	d.http = &http.Client{Transport: onDelete{f: func() {
		said <- strings.Contains(out.String(), "stopped waiting")
	}, next: srv.Client().Transport}}
	done := make(chan int, 1)
	go func() { done <- runLogin([]string{srv.URL, "-name", "box"}, t.TempDir(), &out, &out, d) }()
	waitCode(t, &out)
	stop()
	if code := <-done; code == 0 {
		t.Fatalf("exit 0 after Ctrl-C: %s", out.String())
	}
	if !<-said {
		t.Fatalf("the request was withdrawn before the line was shown: %s", out.String())
	}
	if pend, err := q.PendingLogins(queue.DefaultTeam); err != nil || len(pend) != 0 {
		t.Fatalf("still waiting: %v %v", pend, err)
	}
}

// joinDeps is testDeps with a join code in the environment (env) and on standard
// input (in).
func joinDeps(srv *httptest.Server, env, in string) loginDeps {
	d := testDeps(srv, context.Background())
	d.getenv = func(k string) string {
		if k == joinCodeEnv {
			return env
		}
		return ""
	}
	d.stdin = strings.NewReader(in)
	return d
}

// agentbus join takes a join code from standard input or the environment, never
// from its command line, and says none back. What is no join code, such as an
// API key pasted by mistake, never reaches control.
func TestJoinCodeSources(t *testing.T) {
	t.Parallel()
	const secret = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	for _, c := range []struct {
		name    string
		args    []string
		env, in string
		want    string
	}{
		{"on the command line", []string{"-code", "abe_" + secret}, "", "", "never given on the command line"},
		{"glued to its flag", []string{"--code=abe_" + secret}, "", "", "never given on the command line"},
		{"as an argument", []string{"abe_" + secret}, "", "", "never given on the command line"},
		{"twice", []string{"-code-stdin"}, "abe_" + secret, "abe_" + secret, "give the join code once"},
		{"none on standard input", []string{"-code-stdin"}, "", "", "standard input holds is not a join code"},
		{"an API key", []string{"-code-stdin"}, "", "abp_" + secret + "\n", "standard input holds is not a join code"},
		{"an API key in the environment", nil, "abp_" + secret, "", "AGENTBUS_JOIN_CODE holds is not a join code"},
	} {
		asked := false
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
		var b bytes.Buffer
		code := runLogin(append([]string{srv.URL}, c.args...), t.TempDir(), &b, &b, joinDeps(srv, c.env, c.in))
		srv.Close()
		if code != 2 || !strings.Contains(b.String(), c.want) || strings.Contains(b.String(), secret) || asked {
			t.Errorf("%s: exit %d, asked %t, %q; want %q", c.name, code, asked, b.String(), c.want)
		}
	}
}

// A machine with a code joins with nobody at the control: it shows no code to
// type, its saved token is a runner's, and the line that starts the runner holds
// neither the code nor its flag.
func TestJoinWithACodeFinishesByItself(t *testing.T) {
	t.Parallel()
	for _, from := range []string{"stdin", "environment"} {
		srv, js, _ := loginControl(t)
		code := js.NewJoinCode(nil, "")
		args, d := []string{srv.URL, "-name", "box"}, joinDeps(srv, code, "")
		if from == "stdin" {
			args, d = append(args, "-code-stdin"), joinDeps(srv, "", code+"\n")
		}
		home := t.TempDir()
		var b bytes.Buffer
		if exit := runLogin(args, home, &b, &b, d); exit != 0 {
			t.Fatalf("%s: exit %d: %s", from, exit, b.String())
		}
		out := b.String()
		if !signedIn(stateOf(home)) || !strings.Contains(out, "agentbus runner -server "+srv.URL+" -name box\n") ||
			strings.Contains(out, code) || strings.Contains(out, "-code") || strings.Contains(out, "approve it with this code") {
			t.Errorf("%s: %s", from, out)
		}
	}
}

// Once joined, join goes on as agentbus runner with its own flags, on the folder
// it joined with, and ends with its exit code. It does not with -add-only, nor
// when it did not join.
func TestJoinGoesOnAsTheRunner(t *testing.T) {
	t.Parallel()
	srv, js, _ := loginControl(t)
	for _, c := range []struct {
		name, code string
		args       []string
		exit       int
		runs       string
	}{
		{"joined", js.NewJoinCode(nil, ""), []string{"-name", "box"}, 7, "runner -server " + srv.URL + " -name box"},
		{"only added", js.NewJoinCode(nil, ""), []string{"-name", "box", addOnly}, 0, ""},
		{"not joined", "abe_wrong", []string{"-name", "box"}, 1, ""},
	} {
		home, ran := t.TempDir(), ""
		d := joinDeps(srv, c.code, "")
		d.goOn = func(root string, args []string) int {
			if root != home || !signedIn(stateOf(root)) {
				t.Errorf("%s: the runner starts on %s", c.name, root)
			}
			// The locks of join have ended: the runner may take its own.
			unlock, err := lockLogin(stateOf(root))
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			} else {
				unlock()
			}
			ran = strings.Join(args, " ")
			return 7
		}
		var b bytes.Buffer
		if exit := runLogin(append([]string{srv.URL}, c.args...), home, &b, &b, d); exit != c.exit || ran != c.runs {
			t.Errorf("%s: exit %d, ran %q; want %d, %q\n%s", c.name, exit, ran, c.exit, c.runs, b.String())
		}
	}
}

// agentbus join --help is an answer, not a mistake.
func TestJoinHelp(t *testing.T) {
	t.Parallel()
	for _, arg := range []string{"-h", "-help", "--help"} {
		var out, errb bytes.Buffer
		if exit := runLogin([]string{arg}, t.TempDir(), &out, &errb, loginDeps{}); exit != 0 || errb.Len() != 0 || !strings.Contains(out.String(), addOnly) || !strings.Contains(out.String(), codeStdin) {
			t.Errorf("%s: exit %d\n%s%s", arg, exit, out.String(), errb.String())
		}
	}
}
