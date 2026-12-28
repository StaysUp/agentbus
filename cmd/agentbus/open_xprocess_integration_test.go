//go:build integration

package main

// agentbus open, run as its own process beside a running control: the link it
// prints signs the cockpit in once, with a key of its own, and is refused the
// second time. open asks through the service's socket in the data folder
// and needs no key.

import (
	"bufio"
	"bytes"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/staysup/agentbus/api"
	"github.com/staysup/agentbus/testwait"
)

var reLink = regexp.MustCompile(`http://\S+/\?t=\S+`)

// reAPICode is open's command for a build with no cockpit: the service's
// address, and the code it reads on stdin, for the sign-in API.
var reAPICode = regexp.MustCompile(`(?s)http://(\S+)/api/v0/signin .*?"code":"([0-9a-f]+)"`)

func TestOpenPrintsALinkThatSignsInOnce(t *testing.T) {
	t.Parallel()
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
	if code, body := trade(link); code != http.StatusOK || !strings.Contains(body, `"token":"abp_`) || strings.Contains(body, x.tok) {
		t.Fatalf("the link's first use: %d", code)
	}
	if code, _ := trade(link); code != http.StatusUnauthorized {
		t.Fatalf("the link's second use: %d, want 401", code)
	}
	if code, _ := trade(other); code != http.StatusOK {
		t.Fatalf("the other link after the first was used: %d", code)
	}

	// A data folder no service runs on: refused in plain words, with no link.
	if code, out, errb := runOpenBin(t, x.bin, t.TempDir()); code != 1 || out != "" || !strings.Contains(errb, "no AgentBus service answers on data folder") {
		t.Fatalf("no service: %d, stdout %q, stderr %q", code, out, errb)
	}
}

// A service records its address when it starts and removes it when it
// stops cleanly. The browser path uses this file; agentbus open does not read
// it, it asks the service through its socket. A crash leaves the file
// (signin.go, addressFile).
func TestServiceRecordsItsAddress(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	cmd := exec.Command(agentbusBinary(t), "server", "-listen", "127.0.0.1:0")
	cmd.Env = append(ownEnv(t).Environ(), "AGENTBUS_HOME="+home)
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
	testwait.Recv(t, "the server to stop on SIGTERM", done)
	if _, err := os.Stat(path); err == nil {
		t.Fatal("the address file stayed after the service stopped")
	}
}

// A fresh install, as its own process with its output in a pipe, as under a
// service manager: the first start names the token file that holds the
// first API key and never prints the key (it prints it on a terminal only,
// TestFirstKeyPrintedOnATerminalOnly); no other file of the data folder
// holds it (the service log among them); the next start says nothing of a
// first key.
func TestFirstStartShowsTheFirstKeyOnce(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	bin := agentbusBinary(t)
	startOnce := func() (stdout string) {
		t.Helper()
		cmd := exec.Command(bin, "server", "-listen", "127.0.0.1:0")
		cmd.Env = append(ownEnv(t).Environ(), "AGENTBUS_HOME="+home)
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		cmd.Stderr = io.Discard
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			b.WriteString(sc.Text() + "\n")
			// The last thing a start prints: the sign-in link, or that the
			// cockpit is not packed.
			if strings.Contains(sc.Text(), "/?t=") || strings.Contains(sc.Text(), "cockpit is not packed") {
				break
			}
		}
		_ = cmd.Process.Signal(syscall.SIGTERM)
		go func() { _, _ = io.Copy(io.Discard, out) }()
		_ = cmd.Wait()
		return b.String()
	}
	first := startOnce()
	key := readToken(t, home)
	if !strings.HasPrefix(key, "abp_") || strings.Contains(first, strings.TrimPrefix(key, "abp_")) ||
		!strings.Contains(first, "Your first API key is in "+filepath.Join(home, tokenFile)) {
		t.Fatalf("the first start's output, a pipe, should name the token file and not print the key:\n%s", strings.ReplaceAll(first, key, "<key>"))
	}
	// No file but the token file holds it: the service log among them.
	_ = filepath.Walk(home, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || p == filepath.Join(home, tokenFile) {
			return nil
		}
		if b, _ := os.ReadFile(p); strings.Contains(string(b), strings.TrimPrefix(key, "abp_")) {
			t.Errorf("%s holds the first key", p)
		}
		return nil
	})
	if second := startOnce(); strings.Contains(second, key) || strings.Contains(second, "Your first API key") {
		t.Fatalf("the second start shows a key:\n%s", strings.ReplaceAll(second, key, "<key>"))
	}
}

// runOpenBin runs agentbus open -print in its own process on data folder
// home.
func runOpenBin(t *testing.T, bin, home string) (int, string, string) {
	t.Helper()
	cmd := exec.Command(bin, "open", "-print")
	cmd.Env = append(ownEnv(t).Environ(), "AGENTBUS_HOME="+home, "AGENTBUS_TOKEN=", "AGENTBUS_URL=")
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
// and with no -listen, so it finds control through the socket in control's
// data folder, and answers the link it printed.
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
	if m := reAPICode.FindStringSubmatch(out); link == "" && m != nil {
		link = "http://" + m[1] + "/?t=" + m[2]
	}
	if link == "" {
		t.Fatalf("agentbus open printed no link: %q", out)
	}
	return link
}

// A SIGTERM sent the moment the service says it listens stops it cleanly:
// the signal is caught before that line, so the address file is removed.
// Caught after it, Go's default ended the process and left the file, 16
// times in 40 here (TestServiceRecordsItsAddress on macOS CI, 2026-12-01 to
// 2026-12-05). The race is narrow, so it is tried 20 times; a run that
// misses it can only pass.
func TestServiceStoppedAtItsFirstLineRemovesItsAddress(t *testing.T) {
	t.Parallel()
	bin := agentbusBinary(t)
	for range 20 {
		home := t.TempDir()
		cmd := exec.Command(bin, "server", "-listen", "127.0.0.1:0")
		cmd.Env = append(ownEnv(t).Environ(), "AGENTBUS_HOME="+home)
		stderr, err := cmd.StderrPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		sc := bufio.NewScanner(stderr)
		ready := false
		for !ready && sc.Scan() {
			ready = reListening.MatchString(sc.Text())
		}
		if !ready {
			cmd.Process.Kill()
			cmd.Wait()
			t.Fatal("the service ended before its listening line")
		}
		_ = cmd.Process.Signal(syscall.SIGTERM)
		go func() { _, _ = io.Copy(io.Discard, stderr) }()
		if err := cmd.Wait(); err != nil {
			t.Fatalf("the service did not stop cleanly on SIGTERM: %v", err)
		}
		if _, err := os.Stat(filepath.Join(home, addressFile)); err == nil {
			t.Fatal("the address file stayed after a SIGTERM at the service's first line")
		}
	}
}
