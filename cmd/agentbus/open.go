package main

// agentbus open: a new one-time sign-in link for the agentbus up or server
// that is running, with no restart. It reads the address that service
// recorded in the data folder when it started (addressFile; -listen
// overrides it), and only a loopback address: the main token goes to this
// machine only, never through a proxy and never on to a redirect. It reads
// the main token from the same data folder, asks for a new code
// (POST /api/v0/signin/codes), makes the link with signInLink, as up does,
// prints it and opens it in this desktop's browser. The token is never
// printed.
//
// It refuses to run inside a turn (AGENTBUS_TOKEN set, as every agent's CLI
// has it): the code trades for the main token, and a turn's output goes into
// the record.

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/staysup/agentbus/api"
	"github.com/staysup/agentbus/harness"
)

// openTimeout bounds the one call to the service.
const openTimeout = 15 * time.Second

// openInTurn is the refusal inside a turn. Fixed wording.
const openInTurn = "agentbus open: not inside a turn: a sign-in link would reach the turn's output and the record. Run it in your own terminal"

func runOpen(args []string, home string, getenv func(string) string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("open", flag.ContinueOnError)
	fl.SetOutput(stderr)
	listen := fl.String("listen", "", "the address agentbus up or server listens on, on this machine; by default the one it recorded in the data folder when it started")
	printOnly := fl.Bool("print", false, "print the link only; do not open a browser")
	if err := fl.Parse(args); err != nil {
		return 2
	}
	if fl.NArg() > 0 {
		fmt.Fprintf(stderr, "agentbus open: unexpected argument %q\n", fl.Arg(0))
		return 2
	}
	if getenv(harness.ToolsKeyEnv) != "" {
		fmt.Fprintln(stderr, openInTurn)
		return 2
	}
	var host string
	if *listen != "" {
		h, ok := loopbackTarget(withPort(*listen))
		if !ok {
			fmt.Fprintln(stderr, "agentbus open: -listen must be this machine's address, such as 127.0.0.1:8787 or [::1]:8787; the token is sent to this machine only")
			return 2
		}
		host = h
	} else {
		h, code := recordedAddress(home, stderr)
		if code != 0 {
			return code
		}
		host = h
	}
	path := filepath.Join(home, "token")
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(stderr, "agentbus open: data folder %s has no token: start agentbus up first\n", home)
		return 1
	}
	tok, err := readTokenFile(path)
	if err != nil {
		fmt.Fprintf(stderr, "agentbus open: %v\n", err)
		return 1
	}
	base := "http://" + host
	req, err := http.NewRequest(http.MethodPost, base+api.SignInCodesPath, nil)
	if err != nil {
		fmt.Fprintln(stderr, "agentbus open: the request could not be made")
		return 2
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := openClient().Do(req)
	if err != nil {
		// Fixed wording: Go's error can quote the request.
		fmt.Fprintf(stderr, "agentbus open: no AgentBus service answers on %s. Start agentbus up\n", base)
		return 1
	}
	defer resp.Body.Close()
	var got api.SignInCode
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		fmt.Fprintf(stderr, "agentbus open: the service on %s does not take the token of data folder %s: it runs with another data folder (set AGENTBUS_HOME to it)\n", base, home)
		return 1
	case resp.StatusCode == http.StatusNotFound:
		fmt.Fprintf(stderr, "agentbus open: the service on %s is an older build with no new links: restart it for one\n", base)
		return 1
	case resp.StatusCode != http.StatusOK:
		fmt.Fprintf(stderr, "agentbus open: the service on %s answered status %d\n", base, resp.StatusCode)
		return 1
	case json.NewDecoder(io.LimitReader(resp.Body, 4<<10)).Decode(&got) != nil || got.Code == "":
		fmt.Fprintf(stderr, "agentbus open: the service on %s gave no code\n", base)
		return 1
	}
	link := signInLink(host, got.Code)
	fmt.Fprint(stdout, signInLines(link))
	if !*printOnly {
		openBrowser(home, link, getenv)
	}
	return 0
}

// openClient sends the token to the address asked and nowhere else: no
// proxy from the environment, and a redirect is answered, not followed.
func openClient() *http.Client {
	return &http.Client{
		Timeout:       openTimeout,
		Transport:     &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// loopbackTarget is the host and port open sends the token to for listen:
// a loopback IP as it is, a wildcard (0.0.0.0, ::, or no host) as
// 127.0.0.1, and nothing else.
func loopbackTarget(listen string) (string, bool) {
	if _, err := checkListen(listen); err != nil {
		return "", false
	}
	h := linkHost(listen)
	ip, _, _ := net.SplitHostPort(h)
	if p := net.ParseIP(ip); p == nil || !p.IsLoopback() {
		return "", false
	}
	return h, true
}

// recordedAddress is the address the running service recorded in home
// (addressFile), checked as -listen is. It writes why to stderr and answers
// a non-zero exit code when there is none to use.
func recordedAddress(home string, stderr io.Writer) (string, int) {
	b, err := os.ReadFile(filepath.Join(home, addressFile))
	if errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(stderr, "agentbus open: no agentbus up or server is recorded as running with data folder %s: start agentbus up, or give its address with -listen\n", home)
		return "", 1
	}
	if err != nil {
		fmt.Fprintf(stderr, "agentbus open: the address file in %s could not be read\n", home)
		return "", 1
	}
	u, err := url.Parse(strings.TrimSpace(string(b)))
	if err != nil || u.Scheme != "http" || u.Path != "" {
		fmt.Fprintf(stderr, "agentbus open: the address file in %s does not hold an address: start agentbus up again\n", home)
		return "", 1
	}
	h, ok := loopbackTarget(u.Host)
	if !ok {
		fmt.Fprintf(stderr, "agentbus open: the address file in %s does not hold this machine's address: start agentbus up again\n", home)
		return "", 1
	}
	return h, 0
}
