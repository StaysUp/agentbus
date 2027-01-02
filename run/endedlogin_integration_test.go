//go:build integration

package run

// A login that has ended (#989), on the engine: a turn finds it, and the next
// one on it starts no tool until it changed or works again.

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/store"
	"github.com/staysup/agentbus/testwait"
)

// The stand-in login's two values. Neither may be in the record, the log, an
// error or a file of the runner's.
const (
	endedLoginValue = "STANDIN-LOGIN-THAT-ENDED"
	freshLoginValue = "STANDIN-LOGIN-THAT-WORKS"
)

// loginCodex is a stand-in codex whose login ends. It adds a line to $RAN each
// time it starts, does what the file $MEANWHILE says, and then ends its turn by
// its login: well on the one that works, else as codex-cli 0.164.0 ends one its
// endpoint answered 401.
const loginCodex = `login="${CODEX_HOME:-$HOME/.codex}/auth.json"
echo ran >> "$RAN"
held=$(cat "$login" 2>/dev/null)
[ -n "$CODEX_ACCESS_TOKEN" ] && held=$CODEX_ACCESS_TOKEN
[ -f "$MEANWHILE" ] && . "$MEANWHILE"
if [ "$held" = ` + freshLoginValue + ` ]; then
	echo '{"type":"turn.completed"}'
	exit 0
fi
echo '{"type":"turn.failed","error":{"message":"unexpected status 401 Unauthorized: sign in again"}}'
exit 1`

// loginRig is one runner's folders with loginCodex on them, which outlive an
// engine: start makes the next one, as a runner that starts again does.
type loginRig struct {
	t                        *testing.T
	e                        *Engine
	st                       *store.Store
	person, ran, meanwhile   string
	homes, made, tool, codex string
	calls                    int          // the calls answered made up
	ahead                    atomic.Int64 // how far the engine's clock is ahead
}

// later moves the engine's clock on by d.
func (g *loginRig) later(d time.Duration) { g.ahead.Add(int64(d)) }

func newLoginRig(t *testing.T) *loginRig {
	t.Helper()
	dir := realDir(t)
	g := &loginRig{t: t, person: filepath.Join(dir, "person"), ran: filepath.Join(dir, "ran"), meanwhile: filepath.Join(dir, "meanwhile"),
		homes: filepath.Join(dir, "agents"), made: filepath.Join(dir, "homes-made"), tool: filepath.Join(dir, "codex")}
	g.codex = filepath.Join(g.person, ".codex", "auth.json")
	for k, v := range map[string]string{"HOME": g.person, "CODEX_HOME": "", "RAN": g.ran, "MEANWHILE": g.meanwhile,
		"CODEX_ACCESS_TOKEN": "", "CODEX_API_KEY": "", "OPENAI_API_KEY": ""} {
		t.Setenv(k, v)
	}
	if err := os.WriteFile(g.tool, []byte("#!/bin/sh\n"+loginCodex+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	g.start()
	return g
}

func (g *loginRig) start() {
	g.t.Helper()
	g.e, g.st = scriptEngine(g.t, loginCodex, func(c *Config) {
		c.Wire = func(string, string, Access) (Launch, error) { return Launch{Path: g.tool}, nil }
		c.AgentHomes, c.HomesMade = g.homes, g.made
		c.RunnerName = func() string { return "build-box" }
		c.Logf = func(f string, a ...any) { g.t.Logf(f, a...) }
		c.Now = func() time.Time { return time.Now().Add(time.Duration(g.ahead.Load())) }
	})
}

// logIn writes value to the login file, as the tool's own login command does. The
// file's time is set a second on, so no clock tick decides whether it changed.
func logIn(t *testing.T, file, value string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	was, _ := os.Stat(file)
	if err := os.WriteFile(file, []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
	if was == nil {
		return
	}
	at := was.ModTime().Add(time.Second)
	if err := os.Chtimes(file, at, at); err != nil {
		t.Fatal(err)
	}
}

// home makes agent's home and answers its login file.
func (g *loginRig) home(agent ids.AgentID) string {
	g.t.Helper()
	dir, why := g.e.homes().Make(agent)
	if why != "" {
		g.t.Fatal(why)
	}
	return filepath.Join(dir, ".codex", "auth.json")
}

func (g *loginRig) info() harness.Info {
	g.t.Helper()
	h, ok := harness.Get("codex")
	if !ok {
		g.t.Fatal("no codex")
	}
	return h.Info()
}

// starts is how often the tool was started.
func (g *loginRig) starts() int {
	b, _ := os.ReadFile(g.ran)
	return bytes.Count(b, []byte("\n"))
}

func (g *loginRig) begin(req Request) (*Turn, error) {
	req.Harness, req.Folder, req.Prompt = "codex", realDir(g.t), "hi"
	return g.e.Start(req)
}

// waiting starts a turn on the machine's login that holds login, "" for the one
// in the file, and waits: end lets it go on to its end, and answers it.
func (g *loginRig) waiting(login string) (turn *Turn, end func() store.Turn) {
	g.t.Helper()
	gate := filepath.Join(realDir(g.t), "go")
	script := "LOGIN=" + login + `; rm "$MEANWHILE"; while [ ! -f ` + gate + ` ]; do sleep 0.02; done; held=${LOGIN:-$held}`
	if err := os.WriteFile(g.meanwhile, []byte(script+"\n"), 0o600); err != nil {
		g.t.Fatal(err)
	}
	turn, err := g.begin(Request{OwnLogin: true})
	if err != nil {
		g.t.Fatal(err)
	}
	testwait.Until(g.t, "the turn to wait", func() bool { _, err := os.Stat(g.meanwhile); return err != nil })
	return turn, func() store.Turn {
		g.t.Helper()
		if err := os.WriteFile(gate, nil, 0o600); err != nil {
			g.t.Fatal(err)
		}
		return g.ended(turn)
	}
}

// asked records a call of turn. said records that the vendor answered it with status.
func (g *loginRig) asked(turn *Turn) (said func(status int)) {
	g.t.Helper()
	g.calls++
	call := fmt.Sprintf("ex_%d", g.calls)
	add := func(ev event.Event) {
		g.t.Helper()
		ev.ID, ev.Exchange = "ev_"+string(ev.Kind)+call, call
		ev.Time, ev.Session, ev.Turn = time.Now().UTC(), turn.Session, turn.ID
		if _, _, err := g.st.Append(ev); err != nil {
			g.t.Fatal(err)
		}
	}
	add(event.Event{Kind: event.ModelRequested})
	return func(status int) { g.t.Helper(); add(event.Event{Kind: event.ModelResponded, Status: status}) }
}

// answered records a call of turn and that the vendor answered it with status, or,
// with 0, that it never did.
func (g *loginRig) answered(turn *Turn, status int) {
	g.t.Helper()
	if said := g.asked(turn); status != 0 {
		said(status)
	}
}

// ends runs req to its end and answers it as the record has it.
func (g *loginRig) ends(req Request) store.Turn {
	g.t.Helper()
	turn, err := g.begin(req)
	if err != nil {
		g.t.Fatalf("Start: %v", err)
	}
	return g.ended(turn)
}

func (g *loginRig) ended(turn *Turn) store.Turn {
	g.t.Helper()
	testwait.Recv(g.t, "the turn to end", turn.Done())
	list, err := g.st.Turns(store.TurnQuery{Session: turn.Session, Limit: 2})
	if err != nil || len(list.Turns) != 1 {
		g.t.Fatalf("Turns: %d turns, %v, want the one turn", len(list.Turns), err)
	}
	return list.Turns[0]
}

// refused starts req, which must start no tool, and answers why.
func (g *loginRig) refused(what string, req Request) string {
	g.t.Helper()
	was := g.starts()
	turn, err := g.begin(req)
	if err == nil {
		g.t.Fatalf("%s: the turn started, and ended %q", what, g.ended(turn).Error)
	}
	var r *Refusal
	if !errors.As(err, &r) || r.Status != http.StatusBadRequest {
		g.t.Fatalf("%s: %v, want a refusal", what, err)
	}
	if n := g.starts(); n != was {
		g.t.Fatalf("%s: the tool was started", what)
	}
	return r.Msg
}

func (g *loginRig) works(what string, req Request) {
	g.t.Helper()
	if got := g.ends(req); got.State != "completed" {
		g.t.Fatalf("%s: the turn ended %s, %q", what, got.State, got.Error)
	}
}

// Once a turn failed because its login ended, the next turn on that login
// starts no tool and says the same, in another session and after the runner
// started again, until the person logged in.
func TestATurnOnALoginThatEndedDoesNotStart(t *testing.T) {
	const agent, other = ids.AgentID("a_0123456789abcdef"), ids.AgentID("a_fedcba9876543210")
	for _, c := range []struct {
		name, says string
		req        Request
		login      func(*loginRig) string
	}{
		{"the machine's", "Codex's login on build-box no longer works. Run `codex login` there, then send again.",
			Request{OwnLogin: true}, func(g *loginRig) string { return g.codex }},
		{"an agent's own", "Codex's login for this agent on build-box no longer works. Copy the login line from the agent's page in the cockpit, under Logins, and run it there, then send again in a minute.",
			Request{OwnLogin: true, AgentHome: true, AgentID: agent, AgentLogin: harness.AgentLoginHome}, func(g *loginRig) string { return g.home(agent) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := newLoginRig(t)
			login := c.login(g)
			logIn(t, login, freshLoginValue)
			g.works("before it ended", c.req)

			logIn(t, login, endedLoginValue)
			got := g.ends(c.req)
			if want := c.says + " Codex said: unexpected status 401 Unauthorized: sign in again"; got.State != store.RunFailed || got.Error != recorded(want) {
				t.Fatalf("the turn whose login ended: %s\n%q\nwant\n%q", got.State, got.Error, want)
			}
			if why := g.refused("the next turn", c.req); why != c.says {
				t.Errorf("the next turn says\n%q\nwant\n%q", why, c.says)
			}
			g.start()
			if why := g.refused("after the runner started again", c.req); why != c.says {
				t.Errorf("after the runner started again it says %q", why)
			}

			// Another login of the same tool here is not this one.
			req := Request{OwnLogin: true, AgentHome: true, AgentID: other, AgentLogin: harness.AgentLoginHome}
			logIn(t, g.home(other), freshLoginValue)
			g.works("another agent's own login", req)

			// The runner's own files say nothing of the login.
			_ = filepath.WalkDir(g.made, func(p string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				if b, _ := os.ReadFile(p); bytes.Contains(b, []byte("STANDIN")) {
					t.Errorf("%s holds the login's value", p)
				}
				return nil
			})

			logIn(t, login, freshLoginValue)
			g.works("after the person logged in", c.req)
			g.works("and the one after", c.req)
		})
	}
}

// A person who logs in again while the turn that finds the login ended still
// runs is asked for nothing more.
func TestALoginRenewedWhileItsTurnFailsStartsTheNext(t *testing.T) {
	g := newLoginRig(t)
	logIn(t, g.codex, endedLoginValue)
	// The stand-in read its login, and then the file changed: its time is set
	// apart by hand, so no clock tick decides.
	if err := os.WriteFile(g.meanwhile, []byte("printf "+freshLoginValue+` > "$login"; touch -t 203001010000 "$login"`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := g.ends(Request{OwnLogin: true}); got.State != store.RunFailed || !strings.Contains(got.Error, "no longer works") {
		t.Fatalf("the turn whose login ended: %s, %q", got.State, got.Error)
	}
	g.works("the next turn", Request{OwnLogin: true})
}

// Turns on one login run side by side and end in any order. What the vendor said
// last of the login counts, not which turn ended last: a login it then took works,
// and one it then refused has ended.
func TestTheVendorsLastAnswerOnALoginCounts(t *testing.T) {
	const took, refused = http.StatusOK, http.StatusUnauthorized
	for _, c := range []struct {
		name   string
		first  int  // the first answer, to the turn that ends last
		second int  // the second, to the turn that ends first
		starts bool // whether the next turn starts
	}{
		{"refused, then taken", refused, took, true},
		{"taken, then refused", took, refused, false},
		{"refused twice", refused, refused, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := newLoginRig(t)
			logIn(t, g.codex, endedLoginValue)
			turn := func(status int) (*Turn, func() store.Turn) {
				if status == took {
					return g.waiting(freshLoginValue)
				}
				return g.waiting("")
			}
			state := map[int]string{took: "completed", refused: store.RunFailed}
			one, endOne := turn(c.first)
			two, endTwo := turn(c.second)
			g.answered(one, c.first)
			g.answered(two, c.second)
			if got := endTwo(); got.State != state[c.second] {
				t.Fatalf("the second turn ended %s, %q", got.State, got.Error)
			}
			if got := endOne(); got.State != state[c.first] {
				t.Fatalf("the first turn ended %s, %q", got.State, got.Error)
			}
			if !c.starts {
				g.refused("the next turn", Request{OwnLogin: true})
				return
			}
			g.ends(Request{OwnLogin: true})
		})
	}
}

// A login the vendor took works, whatever became of the turn's next call: no
// answer, a plan limit or a fault of the vendor's says nothing of the login.
func TestALoginTheVendorTookWorksWhateverCameNext(t *testing.T) {
	for name, next := range map[string]int{"no answer": 0, "a plan limit": http.StatusTooManyRequests, "a fault": http.StatusInternalServerError} {
		t.Run(name, func(t *testing.T) {
			g := newLoginRig(t)
			logIn(t, g.codex, endedLoginValue)
			refused, endRefused := g.waiting("")
			took, endTook := g.waiting(freshLoginValue)
			g.answered(refused, http.StatusUnauthorized)
			g.answered(took, http.StatusOK)
			g.answered(took, next)
			endTook()
			if got := endRefused(); got.State != store.RunFailed {
				t.Fatalf("the turn refused before ended %s", got.State)
			}
			g.ends(Request{OwnLogin: true})
		})
	}
}

// Of two calls a turn makes at once, one is refused and the other, whose reply is over
// later, is taken. Which the vendor answered first is not known, so the login may
// work: the next turn starts. One that is refused and no more marks the login.
func TestACallTakenBesideTheRefusedOneLeavesNoMark(t *testing.T) {
	g := newLoginRig(t)
	logIn(t, g.codex, endedLoginValue)
	turn, end := g.waiting("")
	side, last := g.asked(turn), g.asked(turn)
	last(http.StatusUnauthorized)
	side(http.StatusOK)
	end()

	turn, end = g.waiting("")
	g.answered(turn, http.StatusOK)
	g.answered(turn, http.StatusUnauthorized)
	end()
	g.refused("the turn after one that was refused last", Request{OwnLogin: true})
}

// What only a turn's tool said of its login is as old as its words, though the turn
// is settled later. Another turn the vendor took meanwhile says the login works.
// A call of its own from before, written down only then, does not.
func TestAnEndedLoginIsAsOldAsItsToolsWords(t *testing.T) {
	for name, beside := range map[string]bool{"another turn is taken": true, "its own call is written down": false} {
		t.Run(name, func(t *testing.T) {
			g := newLoginRig(t)
			var slow atomic.Value // the session whose turn settles only on release
			settling, release := make(chan struct{}), make(chan struct{})
			g.e.SetSettle(func(session, _ string) bool {
				if slow.Load() == session {
					close(settling)
					<-release
				}
				return true
			})
			logIn(t, g.codex, endedLoginValue)
			failed, endFailed := g.waiting("")
			taken, endTaken := failed, func() store.Turn { return store.Turn{} }
			if beside {
				taken, endTaken = g.waiting(freshLoginValue)
			}
			slow.Store(failed.Session)
			over := make(chan store.Turn, 1)
			go func() { over <- endFailed() }()
			testwait.Recv(t, "the failed turn to settle", settling)
			g.answered(taken, http.StatusOK)
			endTaken()
			close(release)
			if got := testwait.Recv(t, "the failed turn to end", over); got.State != store.RunFailed {
				t.Fatalf("the turn whose login ended: %s", got.State)
			}
			if beside {
				g.ends(Request{OwnLogin: true})
			} else {
				g.refused("the next turn", Request{OwnLogin: true})
			}
		})
	}
}

// A tool can stay for a while after it said that its login ended. Another turn that
// the vendor took meanwhile is the later word, whatever else was recorded before the
// tool left. The same on either of its outputs.
func TestAToolThatLeavesLateMarksNoLoginTakenMeanwhile(t *testing.T) {
	const words = "Your access token could not be refreshed"
	for name, says := range map[string]string{
		"on its stdout": `echo '{"type":"turn.failed","error":{"message":"` + words + `"}}'`,
		"on its stderr": `echo "ERROR: ` + words + `" >&2`,
	} {
		for _, beside := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, another turn taken %v", name, beside), func(t *testing.T) {
				g := newLoginRig(t)
				logIn(t, g.codex, endedLoginValue)
				dir := realDir(t)
				said, leave := filepath.Join(dir, "said"), filepath.Join(dir, "leave")
				// More than a pipe holds goes out after the words, so once it is all
				// written the runner has read them. They are said again at the end:
				// of its stderr only the last lines are kept.
				fill := "head -c 200000 /dev/zero | tr '\\0' '\\n'"
				if strings.HasSuffix(says, ">&2") {
					fill += " >&2"
				}
				script := `rm "$MEANWHILE"; ` + says + "; " + fill + "; : > " + said + "; while [ ! -f " + leave + " ]; do sleep 0.02; done; " + says + "; exit 1"
				if err := os.WriteFile(g.meanwhile, []byte(script+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				failed, err := g.begin(Request{OwnLogin: true})
				if err != nil {
					t.Fatal(err)
				}
				testwait.Until(t, "the tool to say that its login ended", func() bool { _, err := os.Stat(said); return err == nil })
				if beside {
					taken, endTaken := g.waiting(freshLoginValue)
					g.answered(taken, http.StatusOK)
					if got := endTaken(); got.State != "completed" {
						t.Fatalf("the turn beside it ended %s, %q", got.State, got.Error)
					}
				}
				if err := os.WriteFile(leave, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				if got := g.ended(failed); got.State != store.RunFailed || !strings.Contains(got.Error, "no longer works") {
					t.Fatalf("the turn whose login ended: %s, %q", got.State, got.Error)
				}
				if beside {
					g.ends(Request{OwnLogin: true})
				} else {
					g.refused("the next turn", Request{OwnLogin: true})
				}
			})
		}
	}
}

// A vendor can refuse a login by mistake, where nobody logs in again. So one turn at
// a time is let through from LoginTryEvery after the last refusal, over a start of
// the runner too. A new refusal starts the time again. A turn that works ends it.
func TestALoginThatEndedIsTriedAgainByOneTurnAtATime(t *testing.T) {
	g := newLoginRig(t)
	req := Request{OwnLogin: true}
	logIn(t, g.codex, endedLoginValue)
	_, endOlder := g.waiting("")
	if got := g.ends(req); got.State != store.RunFailed {
		t.Fatalf("the turn whose login ended: %s", got.State)
	}
	g.later(LoginTryEvery / 2)
	g.refused("before the time", req)
	// A turn that ran already is refused too: a new refusal.
	if got := endOlder(); got.State != store.RunFailed {
		t.Fatalf("the older turn ended %s", got.State)
	}
	g.later(LoginTryEvery/2 + time.Minute)
	g.refused("before the time after the newer refusal", req)
	g.start()
	g.refused("the same, after the runner started again", req)

	g.later(LoginTryEvery / 2)
	try, endTry := g.waiting("")
	g.refused("beside the one let through", req)
	g.answered(try, http.StatusUnauthorized)
	g.refused("once that was refused", req)
	if got := endTry(); got.State != store.RunFailed {
		t.Fatalf("the turn let through ended %s", got.State)
	}
	g.refused("after it", req)

	g.later(LoginTryEvery)
	try, endTry = g.waiting(freshLoginValue)
	g.refused("beside the second one let through", req)
	info := g.info()
	if !g.e.LoginEnded(info, "", os.Environ()) {
		t.Error("with no answer yet, the login is not reported ended")
	}
	// It may run for hours: its first call taken says that the login works.
	g.answered(try, http.StatusOK)
	if g.e.LoginEnded(info, "", os.Environ()) {
		t.Error("the login the vendor took is reported ended")
	}
	_, endBeside := g.waiting(freshLoginValue)
	for what, end := range map[string]func() store.Turn{"the turn let through": endTry, "the one beside it": endBeside} {
		if got := end(); got.State != "completed" {
			t.Fatalf("%s ended %s, %q", what, got.State, got.Error)
		}
	}
	if _, err := os.Stat(g.e.heldLogin(info, "", os.Environ()).mark); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the mark is still there: %v", err)
	}
	g.ends(req)
}

// The vendor took the turn that was let through, and then refused another one. The
// first may run for hours with no call, and does not hold up the next try. Its own
// end then leaves that one its place.
func TestATryTakenBeforeANewerRefusalHoldsNoPlace(t *testing.T) {
	g := newLoginRig(t)
	req := Request{OwnLogin: true}
	logIn(t, g.codex, endedLoginValue)
	g.ends(req)
	g.later(LoginTryEvery)
	first, endFirst := g.waiting(freshLoginValue)
	g.answered(first, http.StatusOK)
	beside, endBeside := g.waiting("")
	g.answered(beside, http.StatusUnauthorized)
	if got := endBeside(); got.State != store.RunFailed {
		t.Fatalf("the turn beside it ended %s", got.State)
	}
	g.later(LoginTryEvery - time.Minute)
	g.refused("before the time after the newer refusal", req)
	g.later(time.Minute)
	second, endSecond := g.waiting(freshLoginValue)
	g.refused("beside the second one let through", req)
	if got := endFirst(); got.State != "completed" {
		t.Fatalf("the first one let through ended %s, %q", got.State, got.Error)
	}
	g.refused("once the first one ended", req)
	g.answered(second, http.StatusOK)
	if got := endSecond(); got.State != "completed" {
		t.Fatalf("the second one let through ended %s, %q", got.State, got.Error)
	}
	g.ends(req)
}

// A turn let through that says nothing of the login leaves its place to the next one,
// at once: it ended by something else, or never started.
func TestATryThatSaysNothingLeavesItsPlace(t *testing.T) {
	g := newLoginRig(t)
	req := Request{OwnLogin: true}
	logIn(t, g.codex, endedLoginValue)
	g.ends(req)
	g.later(LoginTryEvery)

	unrecorded := req
	unrecorded.Recorded = func(string) error { return errors.New("control is away") }
	var r *Refusal
	if _, err := g.begin(unrecorded); !errors.As(err, &r) || r.Msg != startNotRecorded {
		t.Fatalf("a turn whose start is not recorded: %v", err)
	}
	if err := os.WriteFile(g.meanwhile, []byte(`rm "$MEANWHILE"; echo '{"type":"turn.failed","error":{"message":"unexpected status 429 Too Many Requests"}}'; exit 1`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := g.ends(req); got.State != store.RunFailed || strings.Contains(got.Error, "no longer works") {
		t.Fatalf("a plan limit: %s, %q", got.State, got.Error)
	}
	if got := g.ends(req); !strings.Contains(got.Error, "no longer works") {
		t.Fatalf("the one after it: %s, %q", got.State, got.Error)
	}
	g.refused("after that refusal", req)

	// The clock was set back: nobody waits until it is there again.
	g.later(-24 * time.Hour)
	g.ends(req)
	g.refused("after a refusal by the new clock", req)
}

// An older refusal, known only once its turn ended, does not start the time again.
func TestAnOlderRefusalDoesNotStartTheTimeAgain(t *testing.T) {
	g := newLoginRig(t)
	logIn(t, g.codex, endedLoginValue)
	older, endOlder := g.waiting("")
	newer, endNewer := g.waiting("")
	g.answered(older, http.StatusUnauthorized)
	g.answered(newer, http.StatusUnauthorized)
	endNewer()
	g.later(LoginTryEvery - time.Minute)
	endOlder()
	g.refused("before the time", Request{OwnLogin: true})
	g.later(time.Minute)
	g.ends(Request{OwnLogin: true})
}

// A turn that already ran when another found the login ended, and whose vendor
// then took it, says it works: the next turn starts.
func TestALoginTheVendorTakesAgainStartsTheNext(t *testing.T) {
	g := newLoginRig(t)
	logIn(t, g.codex, endedLoginValue)
	running, end := g.waiting(freshLoginValue)
	if got := g.ends(Request{OwnLogin: true}); got.State != store.RunFailed {
		t.Fatalf("the second turn ended %s", got.State)
	}
	g.refused("the third turn", Request{OwnLogin: true})
	g.answered(running, http.StatusOK)
	if got := end(); got.State != "completed" {
		t.Fatalf("the first turn ended %s, %q", got.State, got.Error)
	}
	g.ends(Request{OwnLogin: true})
}

// Codex renews its login in place, so the file changes while a turn runs on it. What
// the vendor then takes of that turn is the login that is there, as far as anybody can
// tell: another turn it refused before does not hold the next one up.
func TestALoginRenewedWhileATurnIsTakenStartsTheNext(t *testing.T) {
	g := newLoginRig(t)
	logIn(t, g.codex, endedLoginValue)
	running, end := g.waiting(freshLoginValue)
	logIn(t, g.codex, endedLoginValue)
	beside, endBeside := g.waiting("")
	g.answered(beside, http.StatusUnauthorized)
	if got := endBeside(); got.State != store.RunFailed {
		t.Fatalf("the turn on the renewed login ended %s", got.State)
	}
	g.refused("the turn after it", Request{OwnLogin: true})
	g.answered(running, http.StatusOK)
	if got := end(); got.State != "completed" {
		t.Fatalf("the first turn ended %s, %q", got.State, got.Error)
	}
	g.ends(Request{OwnLogin: true})
}

// A turn was taken by the last thing in the record as another's tool left and said
// that the login ended. Which came first is not known, so the next turn starts.
func TestAnAnswerAtTheFailedToolsExitLeavesNoMark(t *testing.T) {
	g := newLoginRig(t)
	logIn(t, g.codex, endedLoginValue)
	_, endFailed := g.waiting("")
	taken, endTaken := g.waiting(freshLoginValue)
	g.answered(taken, http.StatusOK)
	if got := endFailed(); got.State != store.RunFailed {
		t.Fatalf("the turn whose login ended: %s", got.State)
	}
	if got := endTaken(); got.State != "completed" {
		t.Fatalf("the turn beside it ended %s, %q", got.State, got.Error)
	}
	g.ends(Request{OwnLogin: true})
}

// Claude Code asks HEAD /api/hello with no login. That the vendor answers it says
// nothing of the login another turn was refused on.
func TestACallWithNoLoginTakesNoMarkAway(t *testing.T) {
	g := newLoginRig(t)
	logIn(t, g.codex, endedLoginValue)
	failed, endFailed := g.waiting("")
	beside, endBeside := g.waiting(freshLoginValue)
	g.answered(failed, http.StatusUnauthorized)
	if got := endFailed(); got.State != store.RunFailed {
		t.Fatalf("the turn whose login ended: %s", got.State)
	}
	if _, _, err := g.st.Append(event.Event{ID: "ev_hello", Kind: event.VendorCalled, Call: "HEAD /api/hello", Status: http.StatusOK,
		Time: time.Now().UTC(), Session: beside.Session, Turn: beside.ID}); err != nil {
		t.Fatal(err)
	}
	endBeside()
	g.refused("the next turn", Request{OwnLogin: true})
}

// The person logged in again while a turn ran, and that login ended too. The
// older turn's own end says nothing of it.
func TestALateTurnOnAnOlderLoginLeavesTheMark(t *testing.T) {
	g := newLoginRig(t)
	logIn(t, g.codex, endedLoginValue)
	_, end := g.waiting("")
	logIn(t, g.codex, endedLoginValue)
	if got := g.ends(Request{OwnLogin: true}); got.State != store.RunFailed {
		t.Fatalf("the turn on the newer login ended %s", got.State)
	}
	if got := end(); got.State != store.RunFailed {
		t.Fatalf("the turn on the older login ended %s", got.State)
	}
	g.refused("the next turn", Request{OwnLogin: true})
}

// A runner may hold two logins of Claude Code: a token in its environment, and the
// stored one, which alone a turn in its agent's home may use. The stored one's end
// says nothing of the token, and the agent's next turn starts once it was renewed.
func TestAStoredLoginThatEndedBesideATokenThatWorks(t *testing.T) {
	const agent = ids.AgentID("a_0123456789abcdef")
	e, st := signInEngine(t, `[ -n "$CLAUDE_CODE_OAUTH_TOKEN" ] && exit 0
[ "$(cat "$HOME/.claude/.credentials.json")" = `+freshLoginValue+` ] && exit 0
`+expiredClaude, "build-box")
	claude, _ := harness.Get("claude")
	info := claude.Info()
	for _, k := range slices.Concat(info.HomeLogin.Clear, slices.Collect(maps.Keys(info.HomeLogin.Stores))) {
		t.Setenv(k, "")
	}
	t.Setenv(info.LoginEnv, "STANDIN-TOKEN")
	login := filepath.Join(os.Getenv("HOME"), info.HomeLogin.Files[0])
	inItsHome := Request{OwnLogin: true, AgentHome: true, AgentID: agent, AgentLogin: harness.AgentLoginMachine}

	logIn(t, login, endedLoginValue)
	if got := endedTurn(t, e, st, inItsHome); got.State != store.RunFailed || !strings.Contains(got.Error, "no longer works. Run `claude auth login` there,") {
		t.Fatalf("the turn whose login ended: %s, %q", got.State, got.Error)
	}
	if e.LoginEnded(info, "", os.Environ()) {
		t.Error("the token is reported ended")
	}
	if got := endedTurn(t, e, st, Request{OwnLogin: true}); got.State != "completed" {
		t.Errorf("a turn on the token: %s, %q", got.State, got.Error)
	}
	logIn(t, login, freshLoginValue)
	if got := endedTurn(t, e, st, inItsHome); got.State != "completed" {
		t.Errorf("after the person logged in again: %s, %q", got.State, got.Error)
	}
}

// A login the runner's own environment holds (claude setup-token's, codex's
// access token) changes only when the runner starts again. The tool's login
// command does not change it, so a person is told what does.
func TestAnEndedLoginInTheEnvironmentHoldsUntilTheRunnerStartsAgain(t *testing.T) {
	g := newLoginRig(t)
	t.Setenv("CODEX_ACCESS_TOKEN", endedLoginValue)
	req := Request{OwnLogin: true}
	const says = "Codex's login on build-box no longer works. The runner there takes it from CODEX_ACCESS_TOKEN: set a new one, start the runner again, then send again."
	if got := g.ends(req); got.State != store.RunFailed || got.Error != recorded(says+" Codex said: unexpected status 401 Unauthorized: sign in again") {
		t.Errorf("the turn whose login ended: %s\n%q\nwant it to start\n%q", got.State, got.Error, says)
	}
	if why := g.refused("the next turn", req); why != says {
		t.Errorf("the next turn says\n%q\nwant\n%q", why, says)
	}
	// A login in the tool's own file does not change which one it uses.
	logIn(t, g.codex, freshLoginValue)
	g.refused("with a login in the file", req)

	t.Setenv("CODEX_ACCESS_TOKEN", freshLoginValue)
	g.start()
	g.works("after the runner started with another", req)
}

// Claude Code takes a token in its settings.json ahead of the one in the runner's
// environment. Once that one was replaced, the next turn starts, with no new start of
// the runner.
func TestATokenReplacedInTheSettingsStartsTheNext(t *testing.T) {
	e, st := signInEngine(t, `grep -q `+freshLoginValue+` "$HOME/.claude/settings.json" && exit 0
`+expiredClaude, "build-box")
	claude, _ := harness.Get("claude")
	info := claude.Info()
	for _, k := range slices.Concat(info.HomeLogin.Clear, slices.Collect(maps.Keys(info.HomeLogin.Stores))) {
		t.Setenv(k, "")
	}
	t.Setenv(info.LoginEnv, "STANDIN-TOKEN")
	settings := filepath.Join(os.Getenv("HOME"), info.ConfigDir, "settings.json")
	token := func(value string) { logIn(t, settings, `{"env":{"`+info.LoginEnv+`":"`+value+`"}}`) }
	token(endedLoginValue)
	if got := endedTurn(t, e, st, Request{OwnLogin: true}); got.State != store.RunFailed {
		t.Fatalf("the turn whose token ended: %s", got.State)
	}
	if !e.LoginEnded(info, "", os.Environ()) {
		t.Fatal("the token is not reported ended")
	}
	token(freshLoginValue)
	if got := endedTurn(t, e, st, Request{OwnLogin: true}); got.State != "completed" {
		t.Errorf("after the token was replaced: %s, %q", got.State, got.Error)
	}
}

// Another failure is no login that ended, and neither is a key's: the next turn
// starts.
func TestAnotherFailureStopsNoTurn(t *testing.T) {
	g := newLoginRig(t)
	logIn(t, g.codex, freshLoginValue)
	if err := os.WriteFile(g.meanwhile, []byte(`echo '{"type":"turn.failed","error":{"message":"unexpected status 429 Too Many Requests"}}'; exit 1`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if got := g.ends(Request{OwnLogin: true}); got.State != store.RunFailed || strings.Contains(got.Error, "no longer works") {
			t.Fatalf("a plan limit: %s, %q", got.State, got.Error)
		}
	}
	if err := os.Remove(g.meanwhile); err != nil {
		t.Fatal(err)
	}
	logIn(t, g.codex, endedLoginValue)
	for range 2 {
		if got := g.ends(Request{Access: harness.API, StandIn: "abs_standin"}); got.State != store.RunFailed || !strings.Contains(got.Error, "was refused") {
			t.Fatalf("a refused key: %s, %q", got.State, got.Error)
		}
	}
	logIn(t, g.codex, freshLoginValue)
	g.works("the machine's login after a key failed", Request{OwnLogin: true})
}
