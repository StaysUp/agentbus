//go:build integration

package main

import (
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	engine "github.com/staysup/agentbus/run"
)

// #933, across processes: the vendor answers a turn on its tool's own login
// with 401. Its runner's gateway records that, and the turn on control says
// which tool, on which machine and how to put it right, then what the tool said,
// though the tool's words are none AgentBus knows. The vendor's refusal of the
// last call, which control has too, does not take that sentence's place. A
// plan limit (429) stands in the vendor's words.
func TestXProcALoginThatEndedSaysWhatToDo(t *testing.T) {
	t.Parallel()
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(string(b), "over the limit") {
			w.WriteHeader(http.StatusTooManyRequests)
			io.WriteString(w, `{"type":"error","error":{"type":"rate_limit_error","message":"the plan is used up"}}`)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		io.WriteString(w, `{"type":"error","error":{"type":"authentication_error","message":"the token is no good"}}`)
	}))
	t.Cleanup(vendor.Close)
	body := func(text string) string {
		return strconv.Quote(`{"model":"claude-haiku-5-5","messages":[{"role":"user","content":"` + text + `"}]}`)
	}
	x := startServerEnv(t, []string{"AGENTBUS_TEST_UPSTREAM=" + vendor.URL}, "claude")
	x.setAgentEnv("AGENTBUS_TEST_UPSTREAM="+vendor.URL, "CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-RUNNER-OWN-LOGIN-FAKE-0123456789",
		"ABTEST_FAKE_AUTH_EXIT=0", `ABTEST_FAKE_BODIES={"*":[`+body("fake turn")+`],"limit":[`+body("over the limit")+`]}`,
		`ABTEST_FAKE_STDOUT={"type":"result","subtype":"success","is_error":true,"result":"it could not go on"}`, "ABTEST_FAKE_EXIT=1")
	x.addRunner("r", t.TempDir())
	fs := x.folders()
	// The login that ended comes last: no turn on it starts after that (#989).
	for _, c := range [][2]string{
		{"limit", "the plan is used up"},
		{"hi", "Claude Code's login on r no longer works. The runner there takes it from CLAUDE_CODE_OAUTH_TOKEN: set a new one, start the runner again, then send again. Claude Code said: it could not go on"},
	} {
		prompt, want := c[0], c[1]
		code, st := x.startTurnX(map[string]any{"agent": "claude", "folder_ref": fs[0].Ref, "machine": fs[0].Machine, "prompt": prompt})
		if code/100 != 2 {
			t.Fatalf("%s: %d %+v", prompt, code, st)
		}
		x.waitTurnEnd(st.Turn, "failed")
		_, raw := x.get("/api/v0/turns/" + st.Turn)
		var got struct {
			Turn struct {
				Error string `json:"error"`
			} `json:"turn"`
		}
		if err := json.Unmarshal(raw, &got); err != nil || got.Turn.Error != want {
			t.Errorf("%s: error %q (%v), want %q\n%s", prompt, got.Turn.Error, err, want, raw)
		}
	}
}

// #989, across processes, on the machine's login and on an agent's own: a login
// ends partway through a turn, though the tool's status command goes on saying it is
// logged in. The turn's work so far is kept. The machine is no longer listed as
// logged in, the session's next turn is told so before the tool starts, in the same
// words, and once the person has logged in again the session goes on from there. One
// that the vendor refused by mistake works again after a time, with no new login.
func TestXProcAnEndedLoginIsKnownBeforeTheNextTurn(t *testing.T) {
	t.Parallel()
	codex := noteXCases()[1]
	var mu sync.Mutex
	var ended bool
	var last string // the last model call the vendor got
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || len(b) == 0 {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		last = string(b)
		// The turn "one" makes a call that is taken, then this one.
		if ended && strings.Contains(last, `"call_id":"c1"`) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"error":{"message":"the token is no good","type":"invalid_request_error"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, codex.reply)
	}))
	t.Cleanup(vendor.Close)
	endLogin := func(is bool) {
		mu.Lock()
		defer mu.Unlock()
		ended = is
	}

	g := &homeLoginRig{runner: "r", person: t.TempDir(), out: filepath.Join(t.TempDir(), "report.json"), argv: filepath.Join(t.TempDir(), "argv.json")}
	g.x = startServerEnv(t, []string{"AGENTBUS_TEST_PROBE_MS=2000", codex.upstreamVar + "=" + vendor.URL}, "codex")
	conf := filepath.Join(g.person, ".codex")
	if err := os.MkdirAll(conf, 0o700); err != nil {
		t.Fatal(err)
	}
	g.x.setAgentEnv("HOME="+g.person, "CODEX_HOME="+conf, "ABTEST_FAKE_HOME_LOGIN=1", "ABTEST_FAKE_FAIL_401=1", "ABTEST_FAKE_OUT="+g.out,
		"ABTEST_FAKE_CODEX_BODY="+codex.first, "ABTEST_FAKE_CODEX_AFTER="+codex.step1, "ABTEST_FAKE_AFTER_PROMPT=one",
		"ABTEST_FAKE_WRITE_PROMPT=one", "ABTEST_FAKE_WRITE=work.txt=half done")
	folder := realTemp(t)
	g.x.addRunner("r", folder)
	fs := g.x.folders()
	g.folderRef, g.machine = fs[0].Ref, fs[0].Machine
	own := g.agent(t, "Coder", "codex", "agent")

	// How the two logins are listed: login, and whether it ended.
	machineRow := func() (string, bool) {
		r, _ := g.x.runnerNamed("r")
		for _, h := range r.Harnesses {
			if h.Name == "codex" {
				if in := slices.Contains(r.Traits, "CLI_CODEX_LOGGED_IN"); in != (h.Login == "yes") {
					t.Errorf("login %s, trait logged in %v", h.Login, in)
				}
				return h.Login, h.Ended
			}
		}
		return "", false
	}
	homeRow := func() (string, bool) {
		row := g.homeLogin(t, own, "codex")
		return row.Login, row.Ended
	}
	for _, c := range []struct {
		name, agent, line, says string
		row, other              func() (string, bool)
	}{
		{"the machine's", "codex", "CODEX_HOME=" + conf + " " + filepath.Join(fakeAgentDir(t), "codex") + " login",
			"Codex's login on r no longer works. Run `codex login` there, then send again.", machineRow, nil},
		{"an agent's own", own, g.waitHomeLogin(t, own, "codex", "no").Line,
			"Codex's login for this agent on r no longer works. Copy the login line from the agent's page in the cockpit, under Logins, and run it there, then send again in a minute.", homeRow, machineRow},
	} {
		logIn := func() {
			t.Helper()
			if code, out := g.run(t, c.line); code != 0 {
				t.Fatalf("%s: %s: exit %d, %q", c.name, c.line, code, out)
			}
		}
		listed := func(login string, ended bool) {
			t.Helper()
			waitFor(t, c.name+" login to be listed "+login, func() bool { l, e := c.row(); return l == login && e == ended })
		}
		session := ""
		turn := func(prompt, state string) (id, why string) {
			t.Helper()
			body := map[string]any{"agent": c.agent, "prompt": prompt}
			if session == "" {
				body["folder_ref"], body["machine"], body["mode"] = g.folderRef, g.machine, "direct"
			} else {
				body["session"] = session
			}
			_ = os.Remove(g.out)
			code, st := g.x.startTurnX(body)
			if code/100 != 2 {
				t.Fatalf("%s: turn %q: %d %+v", c.name, prompt, code, st)
			}
			session = st.Session
			g.x.waitTurnEnd(st.Turn, state)
			_, why = g.x.turnOf(st.Turn)
			return st.Turn, why
		}
		work := filepath.Join(folder, "work.txt")
		_ = os.Remove(work)

		logIn()
		listed("yes", false)
		turn("zero", "completed")

		endLogin(true)
		cut, why := turn("one", "failed")
		if want := c.says + " Codex said: unexpected status 401 Unauthorized: sign in again"; why != want {
			t.Errorf("%s: the turn it ended in says\n%q\nwant\n%q", c.name, why, want)
		}
		listed("no", true)
		if c.other != nil {
			if l, e := c.other(); l != "yes" || e {
				t.Errorf("%s ended, and the other login reads %s, ended %v", c.name, l, e)
			}
		}
		if _, why := turn("two", "failed"); why != c.says {
			t.Errorf("%s: the next turn says\n%q\nwant\n%q", c.name, why, c.says)
		}
		if _, err := os.Stat(g.out); err == nil {
			t.Errorf("%s: the next turn started the tool", c.name)
		}

		// The work so far: the file, and the call the vendor took.
		if b, err := os.ReadFile(work); err != nil || string(b) != "half done" {
			t.Errorf("%s: the cut turn's file: %q, %v", c.name, b, err)
		}
		_, raw := g.x.get("/api/v0/turns/" + cut + "/calls")
		var page struct {
			Calls []struct {
				Status int `json:"status"`
			} `json:"calls"`
		}
		if err := json.Unmarshal(raw, &page); err != nil || len(page.Calls) != 2 || page.Calls[0].Status+page.Calls[1].Status != 200+401 {
			t.Errorf("%s: the cut turn's calls: %s", c.name, raw)
		}

		endLogin(false)
		logIn()
		turn("three", "completed")
		mu.Lock()
		got := last
		mu.Unlock()
		for _, said := range []string{"zero", "one", "three"} {
			if !strings.Contains(got, `"text":"`+said+`"`) {
				t.Errorf("%s: after the new login the session lost %q: %s", c.name, said, got)
			}
		}
		listed("yes", false)

		// The vendor refuses the same login by mistake, and nobody logs in. After a
		// time one turn is let through, and as it works, so does the login.
		endLogin(true)
		turn("one", "failed")
		listed("no", true)
		endLogin(false)
		if _, why := turn("four", "failed"); why != c.says {
			t.Errorf("%s: before the time the next turn says\n%q\nwant\n%q", c.name, why, c.says)
		}
		g.agedMark(t)
		turn("five", "completed")
		listed("yes", false)

		_, events := g.x.get("/api/v0/sessions/" + session + "/events")
		for what, text := range map[string]string{"the record": string(events), "the runner's log": g.x.runnerLogOf("r"), "control's log": g.x.logText()} {
			for _, value := range []string{fakeSubscription, "stand_in"} {
				if strings.Contains(text, value) {
					t.Errorf("%s: %s holds a login's value", c.name, what)
				}
			}
		}
	}
}

// agedMark moves the last refusal of the one login the runner has marked ended back
// by the time after which it is tried again (engine.LoginTryEvery).
func (g *homeLoginRig) agedMark(t *testing.T) {
	t.Helper()
	var marks []string
	_ = filepath.WalkDir(g.x.runnerHomes["r"], func(p string, d fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".ended") {
			if b, err := os.ReadFile(p); err == nil && strings.Contains(string(b), "\n") {
				marks = append(marks, p)
			}
		}
		return nil
	})
	if len(marks) != 1 {
		t.Fatalf("marks: %v, want one", marks)
	}
	b, err := os.ReadFile(marks[0])
	if err != nil {
		t.Fatal(err)
	}
	stamp, when, _ := strings.Cut(string(b), "\n")
	at, err := time.Parse(time.RFC3339Nano, when)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marks[0], []byte(stamp+"\n"+at.Add(-engine.LoginTryEvery).Format(time.RFC3339Nano)), 0o600); err != nil {
		t.Fatal(err)
	}
}
