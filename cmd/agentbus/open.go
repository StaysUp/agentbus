package main

// agentbus open: a new one-time sign-in link for the agentbus up or server
// that is running on this data folder, with no restart. It is only a
// shortcut: it asks the service through its socket in the data folder
// (opensock.go), which needs no key, prints the link and opens it in this
// desktop's browser. With every API key revoked, it is the way back in.
//
// It refuses to run inside a turn (AGENTBUS_TOKEN set, as every agent's CLI
// has it): the link trades for a key of the person's, and a turn's output
// goes into the record.

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"time"

	"github.com/staysup/agentbus/api"
	"github.com/staysup/agentbus/harness"
)

// openTimeout bounds the one call to the service.
const openTimeout = 15 * time.Second

// Fixed wording.
const (
	// openInTurn is the refusal inside a turn.
	openInTurn = "agentbus open: not inside a turn: a sign-in link would reach the turn's output and the record. Run it in your own terminal"
	// addressFileFailed is what the service logs when it cannot record its
	// address. open does not read that file (it asks the socket), so the line
	// says nothing about open, and -listen is retired, so it is no way round.
	addressFileFailed = "the address file in %s could not be written"
	// openListenRetired: open finds the service by its data folder.
	openListenRetired = "agentbus open: -listen is retired: open asks the service through its socket in the data folder; set AGENTBUS_HOME to pick the service"
)

func runOpen(args []string, home string, getenv func(string) string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("open", flag.ContinueOnError)
	fl.SetOutput(stderr)
	listen := fl.String("listen", "", "retired: open asks the service through its socket in the data folder")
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
	if *listen != "" {
		fmt.Fprintln(stderr, openListenRetired)
		return 2
	}
	got, err := askOpenSocket(home)
	switch {
	case errors.Is(err, errNoSocket):
		fmt.Fprintf(stderr, "agentbus open: no AgentBus service answers on data folder %s. Start agentbus up, or set AGENTBUS_HOME to its data folder\n", home)
		return 1
	case err != nil:
		fmt.Fprintf(stderr, "agentbus open: the service on data folder %s gave no link\n", home)
		return 1
	}
	if got.NoCockpit {
		// No page to open: the code still signs in through the API, which
		// is the way back in with every key revoked.
		lines, ok := apiSignInLines(got.Link)
		if !ok {
			fmt.Fprintf(stderr, "agentbus open: the service on data folder %s gave no link\n", home)
			return 1
		}
		fmt.Fprint(stdout, lines)
		return 0
	}
	fmt.Fprint(stdout, signInLines(got.Link))
	if !*printOnly {
		openBrowser(home, got.Link, getenv)
	}
	return 0
}

// apiSignInLines is what open prints for a build with no cockpit: the
// link's code, to trade for a key at the sign-in API, and how to add the
// cockpit. ok is false when link holds no code.
func apiSignInLines(link string) (lines string, ok bool) {
	u, err := url.Parse(link)
	code := ""
	if err == nil {
		code = u.Query().Get("t")
	}
	if code == "" || u.Host == "" {
		return "", false
	}
	// The code goes to curl on stdin, from a here-document, not in its
	// arguments, where another user on this machine could read it while curl
	// runs. --noproxy keeps the request on this machine when a proxy is set.
	return fmt.Sprintf("\nThe cockpit is not packed in this build, so there is no page to open. Sign in with the API instead (the code works once, for %d minutes; run agentbus open for a new one):\n\ncurl --noproxy '*' -X POST http://%s%s -H 'Content-Type: application/json' --data-binary @- <<'EOF'\n{\"code\":\"%s\"}\nEOF\n\nTo add the cockpit, install the release: %s\n\n",
		int(api.SignInTTL.Minutes()), u.Host, api.SignInPath, code, installCommand), true
}
