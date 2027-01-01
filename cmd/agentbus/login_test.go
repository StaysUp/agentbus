package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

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
	return loginDeps{http: srv.Client(), self: "/opt/agentbus/agentbus",
		caps: func() *queue.Capabilities {
			return &queue.Capabilities{OS: "linux"}
		},
		signals: func(context.Context) (context.Context, context.CancelFunc) { return context.WithCancel(ctx) }}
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
		if code := runLogin(c.args, c.home, &b, &b, joinDeps(srv, "abe_x", "")); code == 0 ||
			!strings.Contains(b.String(), c.want) {
			t.Errorf("%v: exit %d, %q; want %q", c.args, code, b.String(), c.want)
		}
	}
	// With no code: where one is made, whatever else is right.
	home := filepath.Join(t.TempDir(), "r")
	var b bytes.Buffer
	if code := runLogin([]string{srv.URL}, home, &b, &b, joinDeps(srv, "", "")); code != 2 || !strings.Contains(b.String(), "Machines page, with Add machine") {
		t.Errorf("with no code: exit %d, %q", code, b.String())
	}
	if _, err := os.Stat(home); err == nil {
		t.Error("a join with no code made the runner's folder")
	}
	if all, _ := q.Runners(queue.DefaultTeam); len(all) != 0 {
		t.Fatalf("asked control: %v", all)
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

// signInRunner joins a machine with runner folder home to the control at base, as
// agentbus join does: with a code made with the main token, for this machine when
// control knows it, and the identity saved in home's state folder.
func signInRunner(t *testing.T, base, mainToken, home, name string) {
	t.Helper()
	post := func(path, tok string, body, out any) int {
		t.Helper()
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest("POST", base+path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode/100 == 2 {
			if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
				t.Fatalf("POST %s: %v", path, err)
			}
		}
		return resp.StatusCode
	}
	// The join names the machine's id, kept in the runner's state folder,
	// where the runner reads it.
	if err := os.MkdirAll(stateOf(home), 0o700); err != nil {
		t.Fatal(err)
	}
	fr, err := folders.Open(filepath.Join(stateOf(home), "folders.json"))
	if err != nil {
		t.Fatal(err)
	}
	var made struct{ Code string }
	status := post("/api/v0/runners/codes", mainToken, map[string]string{"machine": fr.Machine()}, &made)
	if status == http.StatusNotFound {
		status = post("/api/v0/runners/codes", mainToken, map[string]string{}, &made)
	}
	if status != http.StatusOK {
		t.Fatalf("a code for %s: HTTP %d", name, status)
	}
	var in jobs.Enrolled
	if status := post("/api/v0/runner/join", "", jobs.JoinRequest{JoinCode: made.Code, EnrollRequest: jobs.EnrollRequest{Name: name, Capacity: 1, Protocol: jobs.ProtocolVersion,
		Capabilities: &queue.Capabilities{Machine: fr.Machine()}}}, &in); status != http.StatusCreated {
		t.Fatalf("the join of %s: HTTP %d", name, status)
	}
	if err := runner.SaveIdentity(filepath.Join(stateOf(home), runnerState), in.Runner, in.Token, in.Heartbeat, in.Lease); err != nil {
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

// A machine joins with a code from either place, and the line that starts the
// runner holds neither the code nor its flag.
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
			strings.Contains(out, code) || strings.Contains(out, "-code") {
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

// joinWith runs agentbus join on home with a code made for only ("" for a new
// machine), and answers its exit code and what it said.
func joinWith(t *testing.T, srv *httptest.Server, js *jobs.Server, home, only string, change func(*loginDeps), args ...string) (int, string) {
	t.Helper()
	d := joinDeps(srv, js.NewJoinCode(nil, only), "")
	if change != nil {
		change(&d)
	}
	var b bytes.Buffer
	exit := runLogin(append([]string{srv.URL, "-name", "box"}, args...), home, &b, &b, d)
	return exit, b.String()
}

// agentbus join saves the identity agentbus runner starts with, which only this
// user reads, and prints the one line that starts it, which names the runner's
// folder whole. It sets up no service.
func TestJoinSavesTheIdentity(t *testing.T) {
	srv, js, q := loginControl(t)
	dir := realPath(t, t.TempDir())
	t.Chdir(dir) // not parallel: a relative folder is saved, and shown, whole
	exit, out := joinWith(t, srv, js, "data", "", nil, "-folder", "/srv/app")
	home := filepath.Join(dir, "data")
	if exit != 0 || !signedIn(stateOf(home)) {
		t.Fatalf("exit %d, signed in %t: %s", exit, signedIn(stateOf(home)), out)
	}
	if info, err := os.Stat(filepath.Join(stateOf(home), runnerState)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("runner.json: %v %v", info, err)
	}
	all, err := q.Runners(queue.DefaultTeam)
	if err != nil || len(all) != 1 || all[0].Name != "box" || all[0].Caps == nil || all[0].Caps.OS != "linux" || all[0].MachineID() != readMachine(t, home) {
		t.Fatalf("the runner: %+v %v", all, err)
	}
	// It names no sign-in id: control lists the machine by its own.
	if strings.Contains(out, all[0].ID) || !strings.Contains(out, "This machine has joined "+srv.URL) ||
		!strings.Contains(out, "Start the runner with: AGENTBUS_RUNNER_HOME="+home+" /opt/agentbus/agentbus runner -server "+srv.URL+" -name box -folder /srv/app\n") {
		t.Fatalf("out: %s", out)
	}
	// The saved token is the runner's: control takes its heartbeat.
	req, _ := http.NewRequest("POST", srv.URL+"/api/v0/runner/heartbeat", strings.NewReader(`{"capacity":1}`))
	req.Header.Set("Authorization", "Bearer "+savedToken(t, home))
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("heartbeat with the saved token: %v %v", err, resp)
	}
	resp.Body.Close()
	if left, _ := filepath.Glob(filepath.Join(stateOf(home), "*.tmp")); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}

// A join that does not get the machine in, or cannot keep what it got, leaves the
// machine with the identity it had. One that does replaces it, and keeps the old
// file beside it. The old token is never sent nor shown.
func TestAJoinThatFailsKeepsTheIdentity(t *testing.T) {
	t.Parallel()
	srv, js, _ := loginControl(t)
	home := filepath.Join(t.TempDir(), "data")
	if exit, out := joinWith(t, srv, js, home, "", nil); exit != 0 {
		t.Fatalf("first: %d %s", exit, out)
	}
	machine, statePath := readMachine(t, home), filepath.Join(stateOf(home), runnerState)
	before, _ := os.ReadFile(statePath)
	oldTok, oldID := savedToken(t, home), runner.SavedID(statePath)
	log := &tokenLog{next: srv.Client().Transport}
	logged := func(d *loginDeps) { d.http = &http.Client{Transport: log} }

	for what, c := range map[string]struct {
		only   string
		change func(*loginDeps)
		want   string
	}{
		"a plain code":    {"", logged, "does not add a machine by this id, " + machine},
		"another machine": {"con_00000000000000ff", logged, "was made for another machine"},
		"a wrong code":    {"", func(d *loginDeps) { logged(d); d.getenv = func(string) string { return "abe_wrong" } }, "wrong, used or expired"},
		"control away": {"", func(d *loginDeps) {
			d.http = &http.Client{Transport: failing{}}
		}, "could not be reached"},
		"a full disk": {machine, func(d *loginDeps) {
			logged(d)
			d.save = func(string, queue.Runner, string, int64, int64) error { return errors.New("disk full") }
		}, "The identity that was there is back in place."},
	} {
		exit, out := joinWith(t, srv, js, home, c.only, c.change)
		if exit != 1 || !strings.Contains(out, c.want) {
			t.Errorf("%s: exit %d, %s; want %q", what, exit, out, c.want)
		}
		if now, err := os.ReadFile(statePath); err != nil || !bytes.Equal(now, before) {
			t.Errorf("%s changed the identity: %v", what, err)
		}
		if kept, _ := filepath.Glob(statePath + ".replaced-*"); len(kept) != 0 {
			t.Errorf("%s left aside %v", what, kept)
		}
		if readMachine(t, home) != machine {
			t.Errorf("%s changed the machine's id", what)
		}
	}

	exit, out := joinWith(t, srv, js, home, machine, logged)
	newID := runner.SavedID(statePath)
	if exit != 0 || newID == "" || newID == oldID || !strings.Contains(out, "The machine keeps its row at control.") || strings.Contains(out, oldID) || strings.Contains(out, newID) {
		t.Fatalf("again: %d %s", exit, out)
	}
	kept, _ := filepath.Glob(statePath + ".replaced-*")
	if len(kept) != 1 {
		t.Fatalf("kept %v", kept)
	}
	if b, _ := os.ReadFile(kept[0]); !bytes.Equal(b, before) {
		t.Fatal("the old identity was not kept whole")
	}
	if strings.Contains(out, oldTok) || len(log.auth) == 0 {
		t.Fatalf("the old token was shown, or no request was seen (%d)", len(log.auth))
	}
	for _, a := range log.auth {
		if strings.Contains(a, oldTok) {
			t.Fatal("a request carried the old token")
		}
	}
}

// failing is a transport to an address nothing answers at.
type failing struct{}

func (failing) RoundTrip(*http.Request) (*http.Response, error) { return nil, errors.New("refused") }

// Two joins on one runner folder at once: the second is refused before it asks
// control anything, and its code still works.
func TestOneJoinAtATime(t *testing.T) {
	t.Parallel()
	srv, js, q := loginControl(t)
	home := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(stateOf(home), 0o700); err != nil {
		t.Fatal(err)
	}
	unlock, err := lockLogin(stateOf(home))
	if err != nil {
		t.Fatal(err)
	}
	code := js.NewJoinCode(nil, "")
	var b bytes.Buffer
	if exit := runLogin([]string{srv.URL}, home, &b, &b, joinDeps(srv, code, "")); exit != 1 || !strings.Contains(b.String(), "another agentbus join is running here") {
		t.Fatalf("second: %d %s", exit, b.String())
	}
	if all, _ := q.Runners(queue.DefaultTeam); len(all) != 0 {
		t.Fatalf("joined: %v", all)
	}
	unlock()
	b.Reset()
	if exit := runLogin([]string{srv.URL}, home, &b, &b, joinDeps(srv, code, "")); exit != 0 {
		t.Fatalf("once the first ended: %d %s", exit, b.String())
	}
}

// savedToken is the runner token saved in the runner folder home.
func savedToken(t *testing.T, home string) string {
	t.Helper()
	var id struct{ Token string }
	if b, err := os.ReadFile(filepath.Join(stateOf(home), runnerState)); err != nil || json.Unmarshal(b, &id) != nil || id.Token == "" {
		t.Fatalf("no token is saved: %v", err)
	}
	return id.Token
}

// readMachine is the machine id kept in the data folder home.
func readMachine(t *testing.T, home string) string {
	t.Helper()
	fr, err := folders.Open(filepath.Join(stateOf(home), "folders.json"))
	if err != nil {
		t.Fatal(err)
	}
	return fr.Machine()
}
