package main

// The cockpit's sign-in link, like Jupyter's: agentbus up prints
// http://127.0.0.1:<port>/?t=<code> and opens it on a desktop; the cockpit
// trades the code once for the token (api/signin.go). agentbus open
// (open.go) gets a new code from the running service and makes its link with
// the same signInLink. The token itself is never printed.

import (
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/staysup/agentbus/api"
	"github.com/staysup/agentbus/brand"
)

// signInLink is the link that signs the cockpit in, on the address the
// service listens on: loopback for a wildcard listener (0.0.0.0, ::), since
// the browser is on this machine, and the address itself otherwise, so a
// service on [::1] gets an [::1] link.
func signInLink(listen, code string) string {
	return "http://" + linkHost(listen) + "/?t=" + url.QueryEscape(code)
}

// signInLines is what agentbus up and agentbus open print around link.
func signInLines(link string) string {
	return fmt.Sprintf("\nOpen the cockpit (the link works once, for %d minutes; run agentbus open for a new one):\n  %s\n\n",
		int(api.SignInTTL.Minutes()), link)
}

// printSignInLink prints the sign-in link, and when opening was asked and
// no browser opens, why. up -open and open share it, so the message reads
// the same from both.
func printSignInLink(stdout io.Writer, home, link string, tryOpen bool, getenv func(string) string) {
	fmt.Fprint(stdout, signInLines(link))
	if tryOpen {
		if why := openBrowser(home, link, getenv); why != "" {
			fmt.Fprint(stdout, noBrowserLines(why, link))
		}
	}
}

// linkHost is the host and port a browser on this machine reaches a
// service listening on listen by.
func linkHost(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		host, port = "", defaultPort
	}
	if ip := net.ParseIP(host); ip == nil || ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// Why browserCommand opened no browser. Empty means a command was
// returned.
const (
	noBrowserSSH         = "ssh"
	noBrowserNoDisplay   = "no-display"
	noBrowserNoXDGOpen   = "no-xdg-open"
	noBrowserUnsupported = "unsupported"
)

// browserCommand is the command that opens a link on this desktop, or nil
// when there is none to open it on: no display, or a shell over SSH, where
// the browser would open on another person's screen or nowhere. It also
// answers why, so the caller can say it.
func browserCommand(goos string, getenv func(string) string, lookPath func(string) (string, error)) (argv []string, why string) {
	if getenv("SSH_CONNECTION") != "" || getenv("SSH_TTY") != "" {
		return nil, noBrowserSSH
	}
	switch goos {
	case "darwin":
		return []string{"open"}, ""
	case "linux":
		if getenv("DISPLAY") == "" && getenv("WAYLAND_DISPLAY") == "" {
			return nil, noBrowserNoDisplay
		}
		if p, err := lookPath("xdg-open"); err == nil {
			return []string{p}, ""
		}
		return nil, noBrowserNoXDGOpen
	}
	return nil, noBrowserUnsupported
}

// openFile is the page, in the data folder, that the browser is opened on:
// it sends the browser on to the sign-in link. The link is never a
// program's argument, which other users can read in the process list; the
// file is the person's own (0600, in the 0700 data folder).
const openFile = "open.html"

// openFileKept is how long agentbus up keeps the page: long enough for a
// browser that starts cold to read it. agentbus open ends at once and leaves
// its page until the next link replaces it; its code works once, for
// SignInTTL.
const openFileKept = 2 * time.Minute

// openBrowser opens link on a desktop, through openFile in home. It answers
// why no browser opened, or "" when one was started; the browser's own
// answer is not waited on. A failure to write the page or start the browser
// answers "" too and stays silent, as before.
func openBrowser(home, link string, getenv func(string) string) string {
	argv, why := browserCommand(runtime.GOOS, getenv, exec.LookPath)
	if argv == nil {
		return why
	}
	page, err := writeOpenPage(home, link)
	if err != nil {
		return ""
	}
	cmd := exec.Command(argv[0], append(argv[1:], page)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	if err := cmd.Start(); err != nil {
		_ = os.Remove(page)
		return ""
	}
	go func() { _ = cmd.Wait() }()
	time.AfterFunc(openFileKept, func() { removeOpenPage(page, link) })
	return ""
}

// noBrowserLines says why -open opened no browser, and what to do: the SSH
// lines give the forward that makes the printed link work, the others point
// at the link above.
func noBrowserLines(why, link string) string {
	switch why {
	case noBrowserSSH:
		return sshForwardLines(link)
	case noBrowserNoDisplay:
		return "No browser opened: no display here (neither DISPLAY nor WAYLAND_DISPLAY is set). Open the link above in a browser on this machine.\n"
	case noBrowserNoXDGOpen:
		return "No browser opened: xdg-open is not installed. Open the link above in a browser on this machine.\n"
	default:
		return "No browser opened: opening one is not supported on this system. Open the link above in a browser on this machine.\n"
	}
}

// sshForwardLines is the SSH case: the printed link names this machine's
// loopback, unreachable from the laptop, so it gives the forward that makes
// the same link work. The host and port come from the link, the one form
// both callers share.
func sshForwardLines(link string) string {
	host, port := linkHostPort(link)
	switch {
	case host == "::1":
		return "No browser opened: this is an SSH session, and the link above uses [::1], which has no simple tunnel form. Restart with -listen 127.0.0.1:" + port + " and use the new link.\n"
	case isRoutableIPv6(host):
		return "No browser opened: this is an SSH session, and the link above uses IPv6 (" + host + "), which has no simple tunnel form. If your browser reaches it directly over a trusted network, just open the link above; otherwise restart with -listen 127.0.0.1:" + port + " and use the new link.\n"
	case host != "127.0.0.1":
		return "No browser opened: this is an SSH session. If your browser reaches " + host + " directly over a trusted network or VPN, just open the link above: no tunnel needed. Otherwise, on your own machine (not in this shell), run (replace <host> with the ssh target you used to get here; leave it running):\n" +
			"  ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:" + port + ":" + host + ":" + port + " <host>\n" +
			"then open this link on your own machine (the same sign-in, through the tunnel):\n" +
			"  " + forwardLocalURL(link, port) + "\n"
	default:
		return "No browser opened: this is an SSH session, and the link above is this machine's loopback. If it does not open on your machine, forward it first. On your own machine (not in this shell), run (replace <host> with the ssh target you used to get here; leave it running, then open the link above):\n" +
			"  ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:" + port + ":127.0.0.1:" + port + " <host>\n" +
			"The two " + port + "s must match. If ssh says the port is taken, stop what holds it on your machine, or restart with -listen 127.0.0.1:NEWPORT and use the new link.\n"
	}
}

// isRoutableIPv6 reports whether host is an IPv6 literal: -listen takes
// those, and ssh -L has no simple form for them (brackets need quoting
// and old clients vary). The colon test, not To4, also catches
// IPv4-mapped IPv6 (::ffff:192.168.1.10), which To4 reports as IPv4 but
// ssh still needs bracketed. ::1 keeps its own case above.
func isRoutableIPv6(host string) bool {
	ip := net.ParseIP(host)
	return ip != nil && strings.Contains(host, ":")
}

// forwardLocalURL rewrites a printed sign-in link to the forward's local
// end, keeping the port and code: what to open once the forward runs. It
// answers "" when the link does not parse, which never happens where it
// is used: linkHostPort maps an unparseable link to loopback, and only
// the LAN branch calls this.
func forwardLocalURL(link, port string) string {
	u, err := url.Parse(link)
	if err != nil {
		return ""
	}
	u.Host = net.JoinHostPort("127.0.0.1", port)
	return u.String()
}

// linkHostPort reads the host and port back out of a printed sign-in link.
// The link always has both (signInLink); on a link that does not parse it
// answers loopback and the default port.
func linkHostPort(link string) (host, port string) {
	u, err := url.Parse(link)
	if err != nil {
		return "127.0.0.1", defaultPort
	}
	if host = u.Hostname(); host == "" {
		host = "127.0.0.1"
	}
	if port = u.Port(); port == "" {
		port = defaultPort
	}
	return host, port
}

// writeOpenPage writes the page that sends a browser on to link, readable
// by this user only, and answers its path.
func writeOpenPage(home, link string) (string, error) {
	page := filepath.Join(home, openFile)
	return page, writePrivate(page, openPage(link))
}

// writePrivate writes content to path in one rename, readable by this user
// only.
func writePrivate(page, content string) error {
	tmp := page + ".new"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, page); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// addressFile is where agentbus up and server record, in the 0700 data
// folder, the address a browser on this machine reaches them by:
// http://127.0.0.1:<port>. agentbus open sends this data folder's token
// there and nowhere it guessed. It is a protected file
// (settings.dataFiles): a turn that rewrote it could have open send the
// token to a listener of its own. A clean stop removes it; a crash or a
// SIGKILL leaves it, and open then sends the token to whatever listens on
// that loopback port until up starts again.
const addressFile = "address"

// writeAddress records listen's address in home, and answers what it wrote.
func writeAddress(home, listen string) (string, error) {
	content := "http://" + linkHost(listen) + "\n"
	return content, writePrivate(filepath.Join(home, addressFile), content)
}

// removeAddress removes the address file if it still holds content: a later
// start on the same data folder may have written its own.
func removeAddress(home, content string) {
	path := filepath.Join(home, addressFile)
	if b, err := os.ReadFile(path); err == nil && string(b) == content {
		_ = os.Remove(path)
	}
}

// removeOpenPage removes the page if it still sends the browser to link: a
// later start may have written its own.
func removeOpenPage(page, link string) {
	if b, err := os.ReadFile(page); err == nil && string(b) == openPage(link) {
		_ = os.Remove(page)
	}
}

// openPage is the page that sends the browser on to link, replacing itself
// in the history. It is opened from a file, so its head links the brand's
// icons at the service's own address: link's scheme and host, never its
// query, which holds the code.
func openPage(link string) string {
	attr := html.EscapeString(link)
	js, _ := json.Marshal(link)
	icons := ""
	if u, err := url.Parse(link); err == nil && u.Scheme != "" && u.Host != "" {
		icons = brand.Head(html.EscapeString(u.Scheme + "://" + u.Host))
	}
	return "<!doctype html>\n<html><head><meta charset=\"utf-8\"><meta name=\"referrer\" content=\"no-referrer\">" +
		"<meta http-equiv=\"refresh\" content=\"0;url=" + attr + "\"><title>AgentBus</title>" + icons + "</head>\n" +
		"<body><script>location.replace(" + string(js) + ")</script>\n" +
		"<p><a href=\"" + attr + "\">Open the AgentBus cockpit</a></p></body></html>\n"
}
