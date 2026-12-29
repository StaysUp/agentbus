package main

import (
	"bytes"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/staysup/agentbus/api"
)

func runOpenTest(home string, env map[string]string, args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	code := runOpen(append([]string{"-print"}, args...), home, func(k string) string { return env[k] }, &out, &errb)
	return code, out.String(), errb.String()
}

// fakeOpen serves a socket in a short data folder whose link counts the
// codes made.
func fakeOpen(t *testing.T) (home string, codes *int) {
	t.Helper()
	home = shortHome(t)
	n := new(int)
	var log sockLog
	self := func(net.Conn) (int, error) { return os.Getuid(), nil }
	s, say := listenOpenSocket(home, self, true, func() string { *n++; return "http://127.0.0.1:1/?t=abc" }, log.logf)
	if say != "" {
		t.Fatalf("no socket: %s", say)
	}
	t.Cleanup(s.close)
	return home, n
}

// open asks the data folder's socket and prints the link; with no service
// on the data folder it says so and prints nothing.
func TestOpenAsksTheDataFoldersSocket(t *testing.T) {
	t.Parallel()
	home, codes := fakeOpen(t)
	if code, out, errb := runOpenTest(home, nil); code != 0 || !strings.Contains(out, "http://127.0.0.1:1/?t=abc") || *codes != 1 {
		t.Fatalf("open: %d %q %q (%d codes)", code, out, errb, *codes)
	}
	empty := shortHome(t)
	if code, out, errb := runOpenTest(empty, nil); code != 1 || out != "" || !strings.Contains(errb, "no AgentBus service answers on data folder") {
		t.Fatalf("no service: %d %q %q", code, out, errb)
	}
}

// Without -print over SSH, open prints the forward hint under the link:
// nothing opens, so it says why and gives the forward with the link's own
// port.
func TestOpenOverSSHPrintsTheForwardHint(t *testing.T) {
	t.Parallel()
	home, _ := fakeOpen(t)
	var out, errb bytes.Buffer
	ssh := func(k string) string {
		if k == "SSH_CONNECTION" {
			return "1 2 3 4"
		}
		return ""
	}
	if code := runOpen(nil, home, ssh, &out, &errb); code != 0 {
		t.Fatalf("open: %d %q %q", code, out.String(), errb.String())
	}
	got := out.String()
	if !strings.Contains(got, "http://127.0.0.1:1/?t=abc") ||
		!strings.Contains(got, "No browser opened: this is an SSH session") ||
		!strings.Contains(got, "ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:1:127.0.0.1:1 <host>") {
		t.Errorf("open over ssh printed:\n%s", got)
	}
	if errb.String() != "" {
		t.Errorf("open over ssh wrote to stderr: %q", errb.String())
	}
}

// -print stays print-only over SSH: the link, no hint.
func TestOpenPrintOverSSHPrintsNoHint(t *testing.T) {
	t.Parallel()
	home, _ := fakeOpen(t)
	code, out, errb := runOpenTest(home, map[string]string{"SSH_CONNECTION": "1 2 3 4"})
	if code != 0 || !strings.Contains(out, "http://127.0.0.1:1/?t=abc") {
		t.Fatalf("open -print: %d %q %q", code, out, errb)
	}
	if strings.Contains(out, "No browser opened") {
		t.Errorf("open -print over ssh printed a hint:\n%s", out)
	}
}

// On a build with no cockpit, open prints no link to the page that says
// so: it prints the code for the sign-in API, which still trades it for a
// key, the way back in with every key revoked.
func TestOpenWithNoCockpitPrintsTheCodeForTheAPI(t *testing.T) {
	t.Parallel()
	home := shortHome(t)
	svc := keysService(t, home)
	if say := svc.listenOpen(home, kernelPeerUID, false); say != "" {
		t.Fatal(say)
	}
	code, out, errb := runOpenTest(home, nil)
	m := regexp.MustCompile(`"code":"([0-9a-f]+)"`).FindStringSubmatch(out)
	if code != 0 || m == nil || strings.Contains(out, "/?t=") || !strings.Contains(out, "http://"+svc.addr+api.SignInPath) || !strings.Contains(out, installCommand) {
		t.Fatalf("open with no cockpit: %d %q %q", code, out, errb)
	}
	// The code reaches curl on stdin, never in its arguments, and the
	// request goes to the service directly, past any proxy.
	var curl string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "curl ") {
			curl = line
		}
	}
	if strings.Contains(curl, m[1]) || !strings.Contains(curl, "--noproxy '*'") || !strings.Contains(curl, "--data-binary @- <<'EOF'") || !strings.Contains(out, "\n{\"code\":\""+m[1]+"\"}\nEOF\n") {
		t.Fatalf("open with no cockpit, the curl command: %q", out)
	}
	cockpit := signInWith(t, svc, m[1])
	if code, raw := keyCall(t, svc, cockpit, "GET", "/api/v0/sessions", ""); code != http.StatusOK {
		t.Fatalf("the code's key: %d %s", code, raw)
	}
}

// Inside a turn, open refuses and asks nothing: the link would reach the
// turn's output and the record.
func TestOpenRefusesInsideATurn(t *testing.T) {
	t.Parallel()
	home, codes := fakeOpen(t)
	code, out, errb := runOpenTest(home, map[string]string{"AGENTBUS_TOKEN": "abr_x"})
	if code != 2 || out != "" || errb != openInTurn+"\n" {
		t.Fatalf("inside a turn: %d %q %q", code, out, errb)
	}
	if *codes != 0 {
		t.Fatal("open asked for a code from inside a turn")
	}
}

// -listen is retired: open finds the service by its data folder.
func TestOpenListenIsRetired(t *testing.T) {
	t.Parallel()
	home, codes := fakeOpen(t)
	if code, out, errb := runOpenTest(home, nil, "-listen", "127.0.0.1:8787"); code != 2 || out != "" || errb != openListenRetired+"\n" || *codes != 0 {
		t.Fatalf("-listen: %d %q %q", code, out, errb)
	}
}

// A stop removes only the address it wrote: a later start's file stays.
func TestRemoveAddressKeepsALaterStartsFile(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	first, err := writeAddress(home, "127.0.0.1:1111")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writeAddress(home, "127.0.0.1:2222"); err != nil {
		t.Fatal(err)
	}
	removeAddress(home, first)
	b, err := os.ReadFile(filepath.Join(home, addressFile))
	if err != nil || strings.TrimSpace(string(b)) != "http://127.0.0.1:2222" {
		t.Fatalf("a later start's address file: %q %v", b, err)
	}
}
