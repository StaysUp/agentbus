package main

// agentbus join (agentbus login does the same): this machine joins a
// control as a runner. The machine asks control
// (POST /api/v0/runner/login), shows the code control gave, and waits while
// the person types that code on the cockpit's Machines page. Once approved it
// saves its runner identity in the state folder of the runner's own folder
// (runner.json) and goes on as agentbus runner, in the foreground, with the
// flags it was given. -add-only ends it once the machine is added. It sets up
// no background service: it prints the command one would run.
//
// Given a join code made ahead (POST /api/v0/runners/codes), on standard input
// or in the environment, it waits for nobody (joinCode).
//
// It is the only way a machine joins a control: control writes no
// enrollment token since 0.5.1. A later build may take no address to mean
// lorebug.art; this one needs one.
//
// Not a tool's login: a plan turn uses its tool's own login on the machine
// that runs it (0.6.11), logged in there the vendor's way.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/staysup/agentbus/clock"
	"github.com/staysup/agentbus/folders"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/runner"
	"github.com/staysup/agentbus/tokenshape"
)

const loginUsage = "usage: agentbus join URL [-add-only] [agentbus runner's flags: -name NAME -folder DIR -labels a,b]\n" +
	"  URL is control's address, such as http://192.168.1.10:8787. agentbus login URL does the same.\n" +
	"  The machine joins, and its runner runs here until Ctrl-C. -add-only adds the machine and starts no runner.\n" +
	"  It makes no background service: it prints the command that starts the runner again, for one you make.\n" +
	"  With a join code made ahead (POST /api/v0/runners/codes) nobody has to approve it: add -code-stdin and give\n" +
	"  the code on standard input, or set " + joinCodeEnv + "."

// joinCodeEnv holds a join code, for agentbus join. codeStdin is its flag to
// read one from standard input.
const joinCodeEnv, codeStdin = "AGENTBUS_JOIN_CODE", "-code-stdin"

// addOnly is agentbus join's flag to add the machine and start no runner, as a
// setup script does whose service starts it.
const addOnly = "-add-only"

// serviceDoc is where a person reads how to make a service of a runner.
const serviceDoc = "https://github.com/staysup/agentbus#keep-a-runner-running"

// loginDeps is what agentbus login reaches outside itself, so a test can
// stand in for it.
type loginDeps struct {
	http *http.Client
	// self is this program's path, which the printed command runs.
	self string
	// caps is what the machine reports when it asks: its OS and processor,
	// which the Machines page shows.
	caps func() *queue.Capabilities
	// poll, when not zero, is how often to ask, in place of control's.
	poll time.Duration
	// getenv and stdin are where a join code comes from; nil has none.
	getenv func(string) string
	stdin  io.Reader
	// folder is the runner folder for the control at server (controlFolder).
	// Nil is the one runLogin is given.
	folder func(ctx context.Context, server string) (string, error)
	// signals ends the wait on Ctrl-C.
	signals func(context.Context) (context.Context, context.CancelFunc)
	// goOn runs agentbus runner with args on the runner folder root, once the
	// machine has joined, and answers its exit code. Nil starts none.
	goOn func(root string, args []string) int
	// save writes the approved identity; nil is runner.SaveIdentity.
	save func(path string, rn queue.Runner, token string, heartbeatMS, leaseMS int64) error
}

func systemLogin(getenv func(string) string, first string) loginDeps {
	self, _ := os.Executable()
	if p, err := filepath.EvalSymlinks(self); err == nil {
		self = p
	}
	client := &http.Client{Timeout: askLimit}
	var folder func(context.Context, string) (string, error)
	if getenv(runnerHomeEnv) == "" {
		folder = func(ctx context.Context, server string) (string, error) {
			return controlFolder(ctx, client, first, server, true)
		}
	}
	return loginDeps{
		http:   client,
		folder: folder,
		self:   self,
		getenv: getenv,
		stdin:  os.Stdin,
		caps: func() *queue.Capabilities {
			// Its default turns at once, so the machine has it from approval
			// on (runner.DefaultTurnsAtOnce).
			return &queue.Capabilities{OS: runtime.GOOS, Arch: runtime.GOARCH, Inventory: runner.MachineInventory()}
		},
		signals: func(ctx context.Context) (context.Context, context.CancelFunc) {
			return signal.NotifyContext(ctx, os.Interrupt)
		},
	}
}

// joinCode is the join code agentbus join was given, "" for none, and args
// without its flag. It is read from standard input or the environment only:
// anyone on the machine can read a command line. So a code there is refused,
// and never repeated. What has not a join code's shape, such as an API key
// pasted by mistake, is refused before control is sent it.
func (d loginDeps) joinCode(args []string) (code string, rest []string, err error) {
	stdin := false
	for _, a := range args {
		name, _, _ := strings.Cut(a, "=")
		switch {
		case a == codeStdin || a == "-"+codeStdin:
			stdin = true
		case name == "-code" || name == "--code" || strings.HasPrefix(a, tokenshape.EnrollTokenPrefix):
			return "", nil, errors.New("a join code is never given on the command line, which anyone on this machine can read: " +
				"use " + codeStdin + " and give it as one line on standard input, or set " + joinCodeEnv)
		default:
			rest = append(rest, a)
		}
	}
	from := joinCodeEnv
	if d.getenv != nil {
		code = strings.TrimSpace(d.getenv(joinCodeEnv))
	}
	if stdin {
		if code != "" {
			return "", nil, errors.New("give the join code once: " + codeStdin + " or " + joinCodeEnv)
		}
		from = "standard input"
		line, _ := bufio.NewReader(io.LimitReader(d.stdin, 4<<10)).ReadString('\n')
		code = strings.TrimSpace(line)
	}
	if (stdin || code != "") && (!strings.HasPrefix(code, tokenshape.EnrollTokenPrefix) || strings.ContainsAny(code, " \t\r\n")) {
		return "", nil, errors.New("what " + from + " holds is not a join code: make one with POST /api/v0/runners/codes")
	}
	return code, rest, nil
}

// runLogin is agentbus join. The identity it saves goes in the state folder of
// the runner's folder for that control (loginDeps.folder), else of root. Once
// joined, it is that runner (loginDeps.goOn): its exit code is the runner's.
func runLogin(args []string, root string, stdout, stderr io.Writer, d loginDeps) int {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "-help" || args[0] == "--help") {
		fmt.Fprintln(stdout, loginUsage)
		return 0
	}
	var rest []string
	for _, a := range args {
		if a == addOnly || a == "-"+addOnly {
			d.goOn = nil
			continue
		}
		rest = append(rest, a)
	}
	root, runArgs, code := join(rest, root, stdout, stderr, d)
	if code != 0 || d.goOn == nil {
		return code
	}
	return d.goOn(root, runArgs)
}

// join adds the machine, and answers the runner folder it joined with and the
// command line of its runner. code is 0 once it joined. Its locks and its signal
// handling have ended by then: the runner has its own.
func join(args []string, root string, stdout, stderr io.Writer, d loginDeps) (_ string, _ []string, exit int) {
	no := func(code int) (string, []string, int) { return "", nil, code }
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(stderr, "agentbus join needs control's address, such as agentbus join http://192.168.1.10:8787")
		fmt.Fprintln(stderr, loginUsage)
		return no(2)
	}
	target := strings.TrimRight(args[0], "/")
	code, given, err := d.joinCode(args[1:])
	if err != nil {
		fmt.Fprintf(stderr, "agentbus join: %v\n", err)
		return no(2)
	}
	var flags []string
	for _, a := range given {
		if a == "-server" || strings.HasPrefix(a, "-server=") || strings.HasPrefix(a, "--server") {
			fmt.Fprintln(stderr, "agentbus join: control's address is its first argument, not -server")
			return no(2)
		}
		if a == "-enroll-token-file" || strings.HasPrefix(a, "-enroll-token-file=") || strings.HasPrefix(a, "--enroll-token-file") {
			fmt.Fprintln(stderr, "agentbus join: -enroll-token-file was removed in 0.5.1; agentbus join needs none")
			return no(2)
		}
		flags = append(flags, a)
	}
	// The runner's own flags, checked as agentbus runner checks them.
	runArgs := append([]string{"runner", "-server", target}, flags...)
	c, ok := parse(runArgs, "", stderr)
	if !ok {
		return no(2)
	}
	// A -name, checked as jobs.RunnerNameOK checks it (control's checks
	// and UTF-8), before anything is made or asked.
	if !nameOK(c.runnerName) {
		fmt.Fprintf(stderr, "agentbus join: %s\n", nameRule)
		return no(2)
	}
	ctx, cancel := d.signals(context.Background())
	defer cancel()
	if d.folder != nil {
		switch root, err = d.folder(ctx, target); {
		case errors.Is(err, errNoControl):
			if old := runner.OlderControlAt(ctx, d.http, target, build(debug.ReadBuildInfo()).Version); old != nil {
				fmt.Fprintf(stderr, "agentbus join: %s. Then run agentbus join again\n", old)
				return no(1)
			}
			fmt.Fprintln(stderr, "agentbus join: "+notThisRelease)
			return no(1)
		case err != nil:
			fmt.Fprintf(stderr, "agentbus join: %s could not be reached\n", target)
			return no(1)
		}
	}
	// The runner may start in another folder: the command needs the
	// runner's folder whole.
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	home := stateOf(root)
	if err := os.MkdirAll(home, 0o700); err != nil {
		fmt.Fprintf(stderr, "agentbus join: the runner's folder %s could not be made\n", home)
		return no(1)
	}
	// One login at a time on a runner's folder, for its whole run. An identity
	// already here is never read for its token, sent or asked about: this
	// is always a new sign-in, and once approved the old file is kept
	// beside the new one.
	unlock, err := lockLogin(home)
	if err != nil {
		fmt.Fprintf(stderr, "agentbus join: %v\n", err)
		return no(1)
	}
	defer unlock()
	if d.goOn != nil && held(config{home: home}.storePath()+".lock") {
		// Before the code is used up. This runner goes on as it is.
		fmt.Fprintf(stderr, "agentbus join: this machine's runner for that control runs already, in %s. Nothing changed. To sign the machine in again without starting a runner, add %s\n", root, addOnly)
		return no(1)
	}
	name := c.runnerName
	if name == "" {
		name, _ = os.Hostname()
	}
	if name == "" {
		name = "runner"
	}
	labels := c.labels
	if labels == nil {
		labels = []string{"agentbus"}
	}
	if u, _ := url.Parse(target); u != nil && u.Scheme == "http" && !loopbackHost(u.Hostname()) {
		fmt.Fprintln(stdout, "Note: "+target+" is plain http: the runner's token crosses the network unencrypted. Use it only on a network you trust.")
	}

	// The machine's id, which it makes once and keeps in this data folder
	// (folders.json): control names the machine by it from approval on, so
	// it is listed even while its runner speaks an older protocol, and a
	// second join here is the same machine (queue/machines.go).
	fr, err := folders.Open(filepath.Join(home, "folders.json"))
	if err != nil {
		fmt.Fprintf(stderr, "agentbus join: %s/folders.json cannot be read\n", home)
		return no(1)
	}
	caps := d.caps()
	if caps == nil {
		caps = &queue.Capabilities{}
	}
	caps.Machine = fr.Machine()

	var started jobs.LoginStarted
	status, why, err := loginCall(ctx, d.http, "POST", target+"/api/v0/runner/login", "",
		jobs.LoginRequest{EnrollRequest: jobs.EnrollRequest{Name: name, Labels: labels, Protocol: jobs.ProtocolVersion, Capabilities: caps}, JoinCode: code}, &started)
	if err == nil && status == http.StatusBadRequest {
		if old := runner.OldControlOf(ctx, d.http, target, status, "", why, build(debug.ReadBuildInfo()).Version); old != nil {
			fmt.Fprintf(stderr, "agentbus join: %s. Then run agentbus join again\n", old)
			return no(1)
		}
	}
	switch {
	case err != nil:
		fmt.Fprintf(stderr, "agentbus join: %s could not be reached\n", target)
		return no(1)
	case status == http.StatusTooManyRequests:
		fmt.Fprintln(stderr, "agentbus join: too many machines wait for approval on that control; approve or refuse them on its Machines page, then try again")
		return no(1)
	case status == http.StatusNotFound:
		fmt.Fprintln(stderr, "agentbus join: "+notThisRelease)
		return no(1)
	case code != "" && status == http.StatusUnauthorized:
		fmt.Fprintln(stderr, "agentbus join: the join code is wrong, used or expired, or its maker may no longer approve a machine. This machine has not joined. Make a new code, then run agentbus join again")
		return no(1)
	case code != "" && status == http.StatusForbidden:
		fmt.Fprintf(stderr, "agentbus join: the join code was made for another machine. This machine has not joined. Make a code for this one, %s, then run agentbus join again\n", caps.Machine)
		return no(1)
	case code != "" && status == http.StatusConflict:
		fmt.Fprintf(stderr, "agentbus join: that control knows this machine already, and this join code adds a new one only, so nothing changed. Make a code for this machine, %s, then run agentbus join again\n", caps.Machine)
		return no(1)
	case status != http.StatusCreated:
		fmt.Fprintf(stderr, "agentbus join: control refused the request to join (HTTP %d)\n", status)
		return no(1)
	}
	if code == "" {
		fmt.Fprintf(stdout, "\nTo let this machine (%s) work for %s, open its cockpit's Machines page and approve it with this code:\n\n    %s\n\n", name, target, started.Code)
		fmt.Fprintf(stdout, "Waiting for approval, up to %s. Ctrl-C stops waiting.\n", started.Expires.Sub(clock.Now()).Round(time.Minute))
	}

	poll := time.Duration(started.PollMS) * time.Millisecond
	if poll <= 0 {
		poll = jobs.LoginPoll
	}
	if d.poll > 0 {
		poll = d.poll
	}
	var st jobs.LoginState
	for {
		select {
		case <-ctx.Done():
			fmt.Fprintln(stderr, "agentbus join: stopped waiting; the machine has not joined. Run agentbus join again.")
			// Control is told, so the Machines page lists the request no
			// more. Best effort: a control that does not answer lets it
			// expire. Ctrl-C is the system's again first, so a second one
			// ends the command at once.
			cancel()
			wctx, wcancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, _, _ = loginCall(wctx, d.http, "DELETE", target+"/api/v0/runner/login", started.Token, nil, nil)
			wcancel()
			return no(1)
		case <-time.After(poll):
		}
		status, _, err := loginCall(ctx, d.http, "GET", target+"/api/v0/runner/login", started.Token, nil, &st)
		if err != nil || status != http.StatusOK {
			// Control may be restarting: keep asking until the sign-in expires.
			if clock.Now().After(started.Expires) {
				fmt.Fprintln(stderr, "agentbus join: control did not answer before the request to join expired. Run agentbus join again.")
				return no(1)
			}
			continue
		}
		if st.State != queue.LoginPending {
			break
		}
	}
	switch st.State {
	case queue.LoginApproved:
	case queue.LoginRefused:
		fmt.Fprintln(stderr, "agentbus join: the request to join was refused on the Machines page. Nothing was saved.")
		return no(1)
	case queue.LoginExpired:
		fmt.Fprintln(stderr, "agentbus join: nobody approved the request to join within 15 minutes. Run agentbus join again.")
		return no(1)
	default:
		fmt.Fprintf(stderr, "agentbus join: the request to join ended %s. Run agentbus join again.\n", st.State)
		return no(1)
	}
	if st.Runner == nil {
		fmt.Fprintln(stderr, "agentbus join: control approved the request to join but sent no runner. Run agentbus join again.")
		return no(1)
	}
	statePath := filepath.Join(home, runnerState)
	kept := ""
	if _, err := os.Lstat(statePath); err == nil {
		kept = statePath + ".replaced-" + clock.Now().UTC().Format("20060102T150405.000000000Z")
		if err := os.Rename(statePath, kept); err != nil {
			fmt.Fprintf(stderr, "agentbus join: approved, but the identity already in %s could not be kept aside; nothing was changed. "+
				"The sign-in just approved will take no work. Run agentbus join again\n", statePath)
			return no(1)
		}
	}
	save := d.save
	if save == nil {
		save = runner.SaveIdentity
	}
	if err := save(statePath, *st.Runner, started.Token, st.Heartbeat, st.Lease); err != nil {
		// The sign-in kept aside goes back, so a failed write never leaves
		// the machine with none. A link, so nothing written meanwhile is
		// replaced.
		back := ""
		if kept != "" && os.Link(kept, statePath) == nil {
			_ = os.Remove(kept)
			back = " The identity that was there is back in place."
		}
		fmt.Fprintf(stderr, "agentbus join: approved, but %s could not be written.%s "+
			"The sign-in just approved will take no work. Run agentbus join again\n", statePath, back)
		return no(1)
	}
	fmt.Fprintf(stdout, "This machine has joined %s. Its credential is in %s (mode 0600).\n", target, statePath)
	if kept != "" {
		// Control lists the machine once, by its machine id: the new
		// sign-in takes its row over at its first report.
		fmt.Fprintf(stdout, "The identity that was here is kept as %s. The machine keeps its row at control.\n", kept)
	}

	line := shellLine(append([]string{d.self}, runArgs...))
	if d.folder == nil || d.getenv("XDG_DATA_HOME") != "" {
		// Named, since the runner may start with another environment.
		line = runnerHomeEnv + "=" + shellQuote(root) + " " + line
	}
	if d.goOn == nil {
		fmt.Fprintf(stdout, "Start the runner with: %s\n", line)
	} else {
		fmt.Fprintf(stdout, "Its runner runs here now, until Ctrl-C. Start it again with: %s\n", line)
	}
	fmt.Fprintf(stdout, "To keep it running, make a service of that command: %s\n", serviceDoc)
	return root, runArgs, 0
}

// notThisRelease is what join says of an address that answers as no control it
// can join.
const notThisRelease = "that address is not a control of this release, or it keeps no job queue; run the same agentbus release on both"

// loginCall sends one request of agentbus login, with a token when tok is
// not empty, and reads a JSON answer into out on a 2xx.
func loginCall(ctx context.Context, c *http.Client, method, u, tok string, body, out any) (status int, why string, err error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = strings.NewReader(string(b))
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return 0, "", errors.New("bad address")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := c.Do(req)
	if err != nil {
		return 0, "", errors.New("no answer")
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		var no jobs.JobError
		_ = json.Unmarshal(b, &no)
		return resp.StatusCode, no.Error, nil
	}
	if out != nil && json.Unmarshal(b, out) != nil {
		return 0, "", errors.New("not JSON")
	}
	return resp.StatusCode, "", nil
}

// lockLogin holds the runner's folder's login lock until the answer is called.
// A second login there at once is refused.
func lockLogin(home string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(home, "login.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("the lock file in %s could not be opened", home)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("another agentbus join is running here (%s)", home)
		}
		return nil, fmt.Errorf("the runner's folder %s could not be locked", home)
	}
	// Released before the close: a child forked meanwhile holds a copy of
	// the file until it execs, and would keep the lock (store.unlockClose).
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

func loopbackHost(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// shellLine is args as one line a POSIX shell runs as they are.
func shellLine(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = shellQuote(a)
	}
	return strings.Join(out, " ")
}

func shellQuote(a string) string {
	if a != "" && !strings.ContainsAny(a, " \t\n'\"\\$`!*?[]{}()<>|&;#~=%") {
		return a
	}
	return "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
}
