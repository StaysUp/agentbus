package main

import (
	"bytes"
	"net"
	"os"
	"strings"
	"testing"
)

// -url is a setting of up and server, not of a runner, and an address that
// is no clean origin stops the start before anything is written, in plain
// words.
func TestURLFlag(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"up", "server"} {
		var b bytes.Buffer
		c, ok := parse([]string{mode, "-url", "https://control.example"}, t.TempDir(), &b)
		if !ok || c.url != "https://control.example" {
			t.Errorf("%s -url: %v %q %s", mode, ok, c.url, b.String())
		}
	}
	var b bytes.Buffer
	if _, ok := parse([]string{"runner", "-server", "http://127.0.0.1:1", "-url", "https://control.example"}, t.TempDir(), &b); ok || !strings.Contains(b.String(), "not defined: -url") {
		t.Errorf("runner -url: %v %s", ok, b.String())
	}
	for _, bad := range []string{"control.example", "https://control.example/", "https://Control.example", "https://control.example.", "https://control.example:443", "https://control.example/?t=1", "javascript:alert(1)", "https://me:MARK@control.example", "https://127.1"} {
		home := t.TempDir() + "/data"
		_, err := start(config{listen: "127.0.0.1:0", url: bad, home: home, logf: t.Logf})
		if err == nil || !strings.Contains(err.Error(), "-url ") || !strings.Contains(err.Error(), "such as https://control.example") {
			t.Errorf("-url %q: %v", bad, err)
		}
		// A link pasted by mistake may hold a password or a sign-in code.
		if err != nil && (strings.Contains(err.Error(), "t=1") || strings.Contains(err.Error(), "MARK")) {
			t.Errorf("-url %q is quoted back: %v", bad, err)
		}
		if _, serr := os.Stat(home); serr == nil {
			t.Errorf("-url %q: the data folder was made", bad)
		}
	}
}

// Every link control prints starts with -url when there is one; with none it
// starts with the address listened on, loopback for every address, and then
// the person is told to change its start.
func TestLinksStartWithTheURL(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		listen, url, base string
		every             bool
	}{
		{"127.0.0.1:8787", "https://control.example", "https://control.example", false},
		{"0.0.0.0:8787", "https://control.example:8443", "https://control.example:8443", false},
		{"[::]:8787", "http://192.168.1.10:8787", "http://192.168.1.10:8787", false},
		{"127.0.0.1:8787", "", "http://127.0.0.1:8787", false},
		{"[::1]:8787", "", "http://[::1]:8787", false},
		{"192.168.1.10:8787", "", "http://192.168.1.10:8787", false},
		{"0.0.0.0:9000", "", "http://127.0.0.1:9000", true},
		{"[::]:9001", "", "http://127.0.0.1:9001", true},
		{":9002", "", "http://127.0.0.1:9002", true},
	} {
		base := linkBase(c.listen, c.url)
		if base != c.base || everyAddress(c.listen, c.url) != c.every {
			t.Errorf("%s -url %q: base %s every %v, want %s %v", c.listen, c.url, base, everyAddress(c.listen, c.url), c.base, c.every)
		}
		lines := signInLines(signInLink(base, "abc"), c.every)
		if !strings.Contains(lines, "  "+c.base+"/?t=abc\n") {
			t.Errorf("%s -url %q: %q", c.listen, c.url, lines)
		}
		if told := strings.Contains(lines, "change the start of the link, "+c.base+", ") && strings.Contains(lines, "-url"); told != c.every {
			t.Errorf("%s -url %q: told to change the link %v: %q", c.listen, c.url, told, lines)
		}
		if got := notPackedLine(base); !strings.Contains(got, "(its docs: "+c.base+"/docs)") {
			t.Errorf("%s -url %q: %q", c.listen, c.url, got)
		}
	}
	// With no cockpit, the curl command goes to the link's own scheme and host.
	lines, ok := apiSignInLines("https://control.example/?t=abc")
	if !ok || !strings.Contains(lines, " -X POST https://control.example/api/v0/signin ") {
		t.Errorf("no cockpit: %v %q", ok, lines)
	}
	if lines, _ := apiSignInLines("http://[::1]:8787/?t=abc"); !strings.Contains(lines, " -X POST 'http://[::1]:8787/api/v0/signin' ") {
		t.Errorf("no cockpit, IPv6: %q", lines)
	}
	if _, ok := apiSignInLines("ftp://control.example/?t=abc"); ok {
		t.Error("no cockpit: an ftp link was taken")
	}
}

// agentbus open prints the link the service makes, with -url's start, and
// the line that says to change its start when the service says it listens
// on every address with no -url.
func TestOpenPrintsTheURLsLink(t *testing.T) {
	t.Parallel()
	home := shortHome(t)
	svc := keysService(t, home)
	svc.url = "https://control.example"
	if say := svc.listenOpen(home, kernelPeerUID, true); say != "" {
		t.Fatal(say)
	}
	code, out, errb := runOpenTest(home, nil)
	if code != 0 || !strings.Contains(out, "  https://control.example/?t=") || strings.Contains(out, "127.0.0.1") || strings.Contains(out, "change the start") {
		t.Fatalf("open with -url: %d %q %q", code, out, errb)
	}

	every := shortHome(t)
	var log sockLog
	self := func(net.Conn) (int, error) { return os.Getuid(), nil }
	s, say := listenOpenSocket(every, self, true, true, func() string { return "http://127.0.0.1:9000/?t=abc" }, log.logf)
	if say != "" {
		t.Fatal(say)
	}
	defer s.close()
	code, out, errb = runOpenTest(every, nil)
	if code != 0 || !strings.Contains(out, "  http://127.0.0.1:9000/?t=abc\n") || !strings.Contains(out, "change the start of the link, http://127.0.0.1:9000, ") {
		t.Fatalf("open on every address: %d %q %q", code, out, errb)
	}
}
