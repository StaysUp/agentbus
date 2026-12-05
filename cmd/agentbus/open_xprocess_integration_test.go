//go:build integration

package main

// agentbus open, run as its own process beside a running control: the link it
// prints signs the cockpit in once, and is refused the second time. The token
// itself is never printed.

import (
	"bufio"
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/api"
)

var reLink = regexp.MustCompile(`http://\S+/\?t=\S+`)

func TestOpenPrintsALinkThatSignsInOnce(t *testing.T) {
	x := startServer(t)
	u, _ := url.Parse(x.base)

	// Two links in a row, each its own, with no restart.
	link := openLink(t, x)
	other := openLink(t, x)
	if link == other {
		t.Fatal("agentbus open printed the same link twice")
	}

	trade := func(link string) (int, string) {
		l, err := url.Parse(link)
		if err != nil || l.Host != u.Host || l.Path != "/" {
			t.Fatalf("the link %q is not on control's address %s", link, u.Host)
		}
		req, _ := http.NewRequest("POST", x.base+api.SignInPath, strings.NewReader(`{"code":"`+l.Query().Get("t")+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", x.base)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, body := trade(link); code != http.StatusOK || !strings.Contains(body, x.tok) {
		t.Fatalf("the link's first use: %d", code)
	}
	if code, _ := trade(link); code != http.StatusUnauthorized {
		t.Fatalf("the link's second use: %d, want 401", code)
	}
	if code, _ := trade(other); code != http.StatusOK {
		t.Fatalf("the other link after the first was used: %d", code)
	}

	// A data folder whose token control refuses (401), as when it is another
	// service's: refused in plain words, with no link.
	elsewhere := t.TempDir()
	if err := os.WriteFile(filepath.Join(elsewhere, "token"), []byte("not-controls-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	addr, err := os.ReadFile(filepath.Join(x.serverHome, addressFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(elsewhere, addressFile), addr, 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, errb := runOpenBin(t, x.bin, elsewhere); code != 1 || out != "" || !strings.Contains(errb, "does not take the token of data folder") {
		t.Fatalf("a token control refuses: %d, stdout %q, stderr %q", code, out, errb)
	}

	// A service of a build before agentbus open, with no route for it (404).
	older := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(older.Close)
	if err := os.WriteFile(filepath.Join(elsewhere, addressFile), []byte(older.URL+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, errb := runOpenBin(t, x.bin, elsewhere); code != 1 || out != "" || !strings.Contains(errb, "an older build with no new links") {
		t.Fatalf("an older service: %d, stdout %q, stderr %q", code, out, errb)
	}
}

// A service records its address when it starts and removes it when it
// stops cleanly, so open does not send the token to a port a cleanly stopped
// service left. A crash leaves the file (signin.go, addressFile).
func TestServiceRecordsItsAddress(t *testing.T) {
	home := t.TempDir()
	cmd := exec.Command(agentbusBinary(t), "server", "-listen", "127.0.0.1:0")
	cmd.Env = append(os.Environ(), "AGENTBUS_HOME="+home)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	sc := bufio.NewScanner(stderr)
	var base string
	for base == "" && sc.Scan() {
		if m := reListening.FindStringSubmatch(sc.Text()); m != nil {
			base = "http://" + m[1]
		}
	}
	go func() { _, _ = io.Copy(io.Discard, stderr) }()
	path := filepath.Join(home, addressFile)
	b, err := os.ReadFile(path)
	if err != nil || strings.TrimSpace(string(b)) != base {
		t.Fatalf("the address file holds %q (%v), want %s", b, err, base)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the address file's mode: %v %v", info, err)
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the server did not stop on SIGTERM")
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("the address file stayed after the service stopped")
	}
}

// runOpenBin runs agentbus open -print in its own process on data folder
// home.
func runOpenBin(t *testing.T, bin, home string) (int, string, string) {
	t.Helper()
	cmd := exec.Command(bin, "open", "-print")
	cmd.Env = append(os.Environ(), "AGENTBUS_HOME="+home, "AGENTBUS_TOKEN=", "AGENTBUS_URL=")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return code, out.String(), errb.String()
}

// openLink runs agentbus open in its own process, on control's data folder
// and with no -listen, so it finds control by the address control recorded,
// and answers the link it printed.
func openLink(t *testing.T, x *xproc) string {
	t.Helper()
	code, out, errb := runOpenBin(t, x.bin, x.serverHome)
	if code != 0 {
		t.Fatalf("agentbus open: %d: %s", code, errb)
	}
	if strings.Contains(out+errb, x.tok) {
		t.Fatal("agentbus open printed the token")
	}
	link := reLink.FindString(out)
	if link == "" {
		t.Fatalf("agentbus open printed no link: %q", out)
	}
	return link
}
