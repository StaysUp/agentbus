//go:build integration

package main

import (
	"bufio"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/staysup/agentbus/api"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/testwait"
)

// Control on loopback behind a TLS proxy on this machine that keeps Host, as
// a person puts it behind an HTTPS tunnel (#999): control is told the proxy's
// address with -url. Through the proxy, over HTTPS, the person signs in from
// that origin, reads, follows the event stream, and a runner that joined at
// that address takes a turn. A page on http:// of the same name, or a Host
// that names something else, is refused there; a vendor path answers no one
// through it; and the agent's own calls stay on control's loopback. Every
// link control prints starts with the proxy's address (#1000).
//
// The proxy's address is https://127.0.0.1:<its own port>: its certificate
// names 127.0.0.1, and the runner's machine resolves it with no name server.
// Its port is not control's, so the Host check takes it only through -url.
func TestXProcBehindAnHTTPSProxy(t *testing.T) {
	t.Parallel()
	// The proxy first, for its address; it sends on to control once control
	// listens.
	var control atomic.Pointer[httputil.ReverseProxy]
	proxy := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rp := control.Load(); rp != nil {
			rp.ServeHTTP(w, r)
			return
		}
		http.Error(w, "control is not up yet", http.StatusBadGateway)
	}))
	proxy.StartTLS()
	t.Cleanup(proxy.Close)
	public := proxy.URL // https://127.0.0.1:PORT
	client := proxy.Client()

	x := &xproc{t: t, bin: agentbusBinary(t), serverHome: shortHome(t), agentEnv: fakeLoginVars(t)}
	env := append(ownEnv(t).Environ(), usedHome(t, x.serverHome))
	addr, _, _ := x.spawnProc(t, "server", []string{"server", "-listen", "127.0.0.1:0", "-url", public}, env, reListening)
	x.base = "http://" + addr
	x.tok = readToken(t, x.serverHome)
	target := mustURL(x.base)
	control.Store(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target)
		r.Out.Host = r.In.Host // the proxy keeps Host
	}, FlushInterval: -1})
	if !strings.Contains(x.logText(), "people and machines open it at "+public) {
		t.Errorf("control's start line does not name %s:\n%s", public, x.logText())
	}

	// The link agentbus open prints starts with the proxy's address.
	code, out, errb := runOpenBin(t, x.bin, x.serverHome)
	if code != 0 || strings.Contains(out, addr) || strings.Contains(out, "change the start") {
		t.Fatalf("agentbus open: %d %q %q", code, out, errb)
	}
	var signInCode string
	if m := regexp.MustCompile(`\n  (\S+)/\?t=([0-9a-f]+)\n`).FindStringSubmatch(out); m != nil {
		if m[1] != public {
			t.Fatalf("the sign-in link starts with %s, want %s", m[1], public)
		}
		signInCode = m[2]
	} else if m := regexp.MustCompile(`"code":"([0-9a-f]+)"`).FindStringSubmatch(out); m != nil {
		// A build with no cockpit: the curl command goes to the proxy.
		if !strings.Contains(out, " -X POST "+public+api.SignInPath+" ") {
			t.Fatalf("the curl command does not go to %s: %q", public, out)
		}
		signInCode = m[1]
	} else {
		t.Fatalf("agentbus open printed no code: %q", out)
	}

	send := func(method, path, host, origin, tok, body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, public+path, strings.NewReader(body))
		if host != "" {
			req.Host = host
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
			req.Header.Set("Sec-Fetch-Site", "same-origin")
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		var b strings.Builder
		_, _ = bufio.NewReader(resp.Body).WriteTo(&b)
		return resp.StatusCode, b.String()
	}
	trade := `{"code":"` + signInCode + `"}`
	// Refused first, which uses no code: a page on http:// of the proxy's
	// name, and a Host the proxy passes on that names something else.
	if code, body := send("POST", api.SignInPath, "", "http://"+strings.TrimPrefix(public, "https://"), "", trade); code != http.StatusForbidden {
		t.Fatalf("a sign-in from http:// of the proxy's name: %d %s", code, body)
	}
	if code, body := send("POST", api.SignInPath, "rebound.test", "https://rebound.test", "", trade); code != http.StatusForbidden || !strings.Contains(body, "-url") || strings.Contains(body, public) {
		t.Fatalf("a rebound Host: %d %s", code, body)
	}
	code, body := send("POST", api.SignInPath, "", public, "", trade)
	var in api.SignedIn
	if code != http.StatusOK || json.Unmarshal([]byte(body), &in) != nil || in.Token == "" {
		t.Fatalf("the sign-in through the proxy: %d %s", code, body)
	}
	if code, body := send("GET", "/api/v0/sessions", "", "", in.Token, ""); code != http.StatusOK {
		t.Fatalf("a read through the proxy: %d %s", code, body)
	}
	// No vendor path answers through it: control serves none, and the relay
	// takes a call only with a running turn's stand-in.
	if code, body := send("POST", "/v1/messages", "", "", "", `{}`); code != http.StatusNotFound {
		t.Errorf("a vendor path through the proxy: %d %s", code, body)
	}
	if code, body := send("POST", jobs.RelayPrefix+"anthropic/v1/messages", "", "", "", `{}`); code/100 == 2 {
		t.Errorf("the relay through the proxy, with no stand-in: %d %s", code, body)
	}

	// From here the test calls control as the person: through the proxy, with
	// the sign-in.
	x.base, x.tok, x.client = public, in.Token, client
	folder := t.TempDir()
	x.setAgentEnv("ABTEST_FAKE_MARK=" + filepath.Join(folder, "made.txt"))
	runnerAt, pemFile := public, ""
	if runtime.GOOS == "darwin" {
		// Go on macOS trusts only the system's roots, never SSL_CERT_FILE:
		// there the runner joins control's loopback, and the person's side
		// alone goes through the proxy.
		runnerAt = "http://" + addr
		t.Log("macOS: the runner reaches control on loopback, not through the proxy")
	} else {
		pemFile = filepath.Join(t.TempDir(), "proxy.pem")
		if err := os.WriteFile(pemFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: proxy.Certificate().Raw}), 0o600); err != nil {
			t.Fatal(err)
		}
		x.setAgentEnv("SSL_CERT_FILE=" + pemFile)
	}
	home := t.TempDir()
	// The machine joins with the very command the code comes with.
	code, body = send("POST", "/api/v0/runners/codes", "", "", in.Token, "")
	var made api.JoinCode
	if code != http.StatusOK || json.Unmarshal([]byte(body), &made) != nil || !strings.Contains(made.Command, " join "+public+" ") {
		t.Fatalf("a join code through the proxy: %d, command %q", code, made.Command)
	}
	join := exec.Command("sh", "-c", strings.Replace(made.Command, public, runnerAt, 1)+" -add-only -name far")
	join.Env = append(ownEnv(t).Environ(), runnerFolderEnv(home), "PATH="+filepath.Dir(x.bin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	if pemFile != "" {
		join.Env = append(join.Env, "SSL_CERT_FILE="+pemFile)
	}
	join.Stdin = strings.NewReader(made.Code + "\n")
	if out, err := join.CombinedOutput(); err != nil {
		t.Fatalf("the command of the join code, to %s: %v\n%s", runnerAt, err, out)
	}
	x.runRunnerAt(runnerAt, "far", home, folder)
	if !strings.Contains(x.logText(), "runner ready, taking jobs from "+runnerAt) {
		t.Fatalf("the runner does not take jobs from %s", runnerAt)
	}

	// The event stream, through the proxy, as the cockpit follows it.
	req, _ := http.NewRequest("GET", public+"/api/v0/events", nil)
	req.Header.Set("Authorization", "Bearer "+in.Token)
	stream, err := client.Do(req)
	if err != nil || stream.StatusCode != http.StatusOK || stream.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("the stream through the proxy: %v %v", err, stream)
	}
	t.Cleanup(func() { stream.Body.Close() })
	lines := make(chan string, 256)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(stream.Body)
		sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()

	fs := x.folders()
	code, st := x.startTurnX(map[string]any{"agent": "claude", "folder_ref": fs[0].Ref, "machine": fs[0].Machine, "prompt": "hello"})
	if code/100 != 2 || st.Session == "" {
		t.Fatalf("POST /api/v0/turns through the proxy: %d %+v", code, st)
	}
	for {
		line, ok := testwait.Recv2(t, "the turn's end on the stream through the proxy", lines)
		if !ok {
			t.Fatal("the stream through the proxy closed before the turn ended")
		}
		if strings.Contains(line, `"run.ended"`) && strings.Contains(line, st.Session) {
			break
		}
	}
	if !hasKind(x.recordKinds(st.Session), "turn.started") {
		t.Fatalf("control's record of the turn: %v", x.recordKinds(st.Session))
	}
	// The agent ran on the runner, and called control's loopback: it made
	// its mark.
	if _, err := os.Stat(filepath.Join(folder, "made.txt")); err != nil {
		t.Fatalf("the agent did not run: %v", err)
	}
}
