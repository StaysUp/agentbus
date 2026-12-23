//go:build integration

package main

// Adapted from Ahmed Elnashar's #262 reproductions:
// https://gist.github.com/ahmed-elnashar/6dfd04eb669ede04ad103dd44f45631d
// Control and the runner are separate real processes. Only the agent and vendor
// are fake. AGENTBUS_UNRECORDED_BINARY optionally selects an installed release
// for the same before-and-after check, including that release's bundled tools.
// Both builds use the default own replay, as in Ahmed's original reproductions.
// The fake harness has no native resume session.

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/isolation"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

type unrecordedProcess struct {
	cmd  *exec.Cmd
	done chan struct{}
	once sync.Once
	said string // the ready line's last capture: control's address
}

func (p *unrecordedProcess) stop() {
	p.once.Do(func() {
		_ = p.cmd.Process.Signal(syscall.SIGTERM)
		<-p.done
	})
}

func (p *unrecordedProcess) kill() {
	p.once.Do(func() {
		_ = p.cmd.Process.Kill()
		<-p.done
	})
}

type unrecordedCopy struct {
	t                        *testing.T
	x                        *xproc
	folder, runnerHome, fake string
	upstream, addr, shellOut string
	server, runner           *unrecordedProcess
	external                 bool
	ref                      xFolder
	session, workspace       string
}

func newUnrecordedCopy(t *testing.T, putAway bool) *unrecordedCopy {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("requires a user whose chmod 000 directory cannot be read")
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, streamedReply)
	}))
	t.Cleanup(upstream.Close)
	bin := os.Getenv("AGENTBUS_UNRECORDED_BINARY")
	external := bin != ""
	if !external {
		bin = agentbusBinary(t)
	}
	version, err := exec.Command(bin, "version").CombinedOutput()
	if err != nil {
		t.Fatalf("selected binary version: %v %s", err, version)
	}
	fake := fakeAgentOnlyDir(t, "claude")
	if !external {
		fake = fakeAgentDir(t, "claude")
	}
	s := &unrecordedCopy{t: t, folder: t.TempDir(), runnerHome: t.TempDir(),
		fake: fake, upstream: upstream.URL, shellOut: filepath.Join(t.TempDir(), "shell"), external: external}
	s.folder, err = filepath.EvalSymlinks(s.folder)
	if err != nil {
		t.Fatal(err)
	}
	s.x = &xproc{t: t, bin: bin, serverHome: t.TempDir(), agentEnv: fakeLoginVars(t)}
	for path, content := range map[string]string{"a.txt": "base\n", "data/seed.sql": "insert\n", "inner": "base inner\n"} {
		unrecordedWrite(t, s.folder, path, content)
	}
	minutes := 0 // Discard cases isolate the person's action from automatic cleanup.
	if putAway {
		minutes = 1
	}
	seedPolicy(t, s.x.serverHome, fmt.Sprintf("[workspaces]\nput_away_after_minutes = %d\n", minutes))
	steps := map[string][]map[string]any{
		"t1":          {{"write": "a.txt=ours\n"}},
		"t2":          {{"write": "b.txt=t2 work\n"}, {"sh": "chmod 0 data", "out": s.shellOut}},
		"t3":          {{"write": "c.txt=t3\n"}},
		"interrupted": {{"write": "b.txt=interrupted work\n"}, {"wait": filepath.Join(s.folder, "release")}},
		"clean":       {},
	}
	for prompt, list := range steps {
		steps[prompt] = append(append([]map[string]any{{"call": json.RawMessage(claudeMain("@PROMPT@"))}}, list...),
			map[string]any{"call": json.RawMessage(claudeMain(prompt, "s1"))})
	}
	raw, err := json.Marshal(steps)
	if err != nil {
		t.Fatal(err)
	}
	s.x.setAgentEnv("AGENTBUS_TEST_UPSTREAM="+upstream.URL, "ABTEST_FAKE_STEPS="+string(raw))
	s.startServer(0)
	code, raw := s.x.do("PUT", "/api/v0/settings/permissions", map[string]any{
		"workspaces": map[string]any{"put_away_after_minutes": minutes},
	})
	if code != http.StatusOK {
		t.Fatalf("select full Copy: %d %s", code, raw)
	}
	code, raw = s.x.get("/api/v0/settings/permissions")
	var policy struct {
		Workspaces struct {
			Minutes int `json:"put_away_after_minutes"`
		} `json:"workspaces"`
	}
	if code != http.StatusOK || json.Unmarshal(raw, &policy) != nil || policy.Workspaces.Minutes != minutes {
		t.Fatalf("Copy/put-away settings: %d %s", code, raw)
	}
	s.evidence("settings", policy)
	signInRunner(t, s.x.base, s.x.tok, s.runnerHome, "far")
	s.startRunner()
	s.ref = s.x.folders()[0]
	s.evidence("build", map[string]any{"binary": bin, "version": strings.TrimSpace(string(version)), "release_bundle": external})
	// A failed assertion must not leave a mode-000 copy or a live process.
	t.Cleanup(func() {
		s.runner.stop()
		s.server.stop()
		if s.workspace != "" {
			_ = os.Chmod(filepath.Join(s.copyDir(), "data"), 0o755)
		}
	})
	return s
}

func (s *unrecordedCopy) spawn(tag string, args, env []string, ready *regexp.Regexp) *unrecordedProcess {
	s.t.Helper()
	cmd := exec.Command(s.x.bin, args...)
	cmd.Env = env
	stderr, err := cmd.StderrPipe()
	if err != nil {
		s.t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	p := &unrecordedProcess{cmd: cmd, done: make(chan struct{})}
	got := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			s.t.Logf("[%s] %s", tag, sc.Text())
			if m := ready.FindStringSubmatch(sc.Text()); m != nil {
				select {
				case got <- m[len(m)-1]:
				default:
				}
			}
		}
		_ = cmd.Wait()
		close(p.done)
	}()
	s.t.Cleanup(p.stop)
	select {
	case p.said = <-got:
	case <-p.done:
		s.t.Fatalf("%s exited before ready", tag)
	}
	return p
}

func (s *unrecordedCopy) startServer(skewMS int) {
	env := append(os.Environ(), "AGENTBUS_HOME="+s.x.serverHome, "AGENTBUS_TEST_UPSTREAM="+s.upstream)
	if skewMS > 0 {
		env = append(env, fmt.Sprintf("AGENTBUS_TEST_CLOCK_SKEW_MS=%d", skewMS))
	}
	// The first start listens on a port the kernel picks; a restart listens
	// where the first did, where its runner looks for control.
	s.server = s.spawn("unrecorded-control", []string{"server", "-listen", cmp.Or(s.addr, anyPort)}, env, reListening)
	addr := s.server.said // reListening's capture: where it listens
	if s.addr != "" && addr != s.addr {
		s.t.Fatalf("control listens on %s after its restart, want %s", addr, s.addr)
	}
	s.addr = addr
	s.x.base, s.x.tok = "http://"+s.addr, readToken(s.t, s.x.serverHome)
}

func (s *unrecordedCopy) startRunner() {
	logPath := filepath.Join(stateOf(s.runnerHome), "logs", "service.log")
	before, err := os.ReadFile(logPath)
	if err != nil && !os.IsNotExist(err) {
		s.t.Fatal(err)
	}
	env := append(ownEnv(s.t).Environ(), runnerFolderEnv(s.runnerHome),
		"PATH="+s.fake+string(os.PathListSeparator)+ownEnv(s.t).Getenv("PATH"),
		"ABTEST_FAKE_AGENT=1", "ANTHROPIC_BASE_URL=", "OPENAI_BASE_URL=", "CODEX_HOME="+s.t.TempDir(),
		// Full Copy has the unreadable-directory failure and supports resetting
		// the copy. An overlay runner can read the directory and cannot reset it.
		"AGENTBUS_USERNS=off")
	env = append(env, s.x.agentEnv...)
	s.runner = s.spawn("unrecorded-runner", []string{"runner", "-server", s.x.base, "-name", "far", "-folder", s.folder}, env, reRunnerReady)
	if s.external {
		// This start must select its installed bundle after the binary checks
		// its own lock and runs bundled git --version. An older line cannot
		// vouch for a restarted runner or a different selected build.
		after, err := os.ReadFile(logPath)
		if err != nil || !bytes.HasPrefix(after, before) {
			s.t.Fatalf("runner's fresh bundle log: %v", err)
		}
		bundled := false
		for _, line := range strings.SplitAfter(string(after[len(before):]), "\n") {
			if strings.HasSuffix(line, " runner.tools git=bundle\n") {
				bundled = true
			}
		}
		if !bundled {
			s.t.Fatal("selected runner did not use its checked tools bundle")
		}
		s.evidence("runner_bundle", map[string]any{"git": "bundle", "pid": s.runner.cmd.Process.Pid})
	}
	s.x.waitFolders(1)
}

func (s *unrecordedCopy) restart(skewMS int) {
	s.runner.stop()
	s.server.stop()
	s.startServer(skewMS)
	s.startRunner()
	s.evidence("restarted", map[string]any{"control_pid": s.server.cmd.Process.Pid, "runner_pid": s.runner.cmd.Process.Pid, "clock_skew_ms": skewMS})
}

func unrecordedWrite(t *testing.T, root, path, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (s *unrecordedCopy) file(root, path string) string {
	s.t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
	if os.IsNotExist(err) {
		return "<absent>"
	}
	if err != nil {
		s.t.Fatal(err)
	}
	return string(raw)
}

func (s *unrecordedCopy) copyDir() string {
	return filepath.Join(newCopies(s.runnerHome), s.workspace)
}

func (s *unrecordedCopy) evidence(phase string, value any) {
	s.t.Helper()
	raw, err := json.Marshal(map[string]any{"phase": phase, "value": value})
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Logf("UNRECORDED_EVIDENCE %s", raw)
}

func (s *unrecordedCopy) turn(prompt, want string) string {
	s.t.Helper()
	body := map[string]any{"agent": "claude", "prompt": prompt, "session": s.session}
	if s.session == "" {
		delete(body, "session")
		body["folder_ref"], body["machine"], body["isolate"] = s.ref.Ref, s.ref.Machine, true
	}
	code, st := s.x.startTurnX(body)
	if code/100 != 2 || st.Turn == "" {
		s.t.Fatalf("start %s: %d %+v", prompt, code, st)
	}
	state := func() string {
		// Installed versions before the turn-state rename use these names.
		switch got := s.x.turnState(st.Turn); got {
		case "finished":
			return "completed"
		case "stopped":
			return "canceled"
		default:
			return got
		}
	}
	waitFor(s.t, prompt+" ends on control", func() bool {
		got := state()
		return got == "completed" || got == "failed" || got == "canceled"
	})
	code, raw := s.x.get("/api/v0/turns/" + st.Turn)
	s.evidence(prompt, json.RawMessage(raw))
	if code != 200 || state() != want {
		s.t.Fatalf("%s: %d %s, want %s", prompt, code, raw, want)
	}
	if prompt == "t2" {
		var detail struct {
			Turn struct {
				Error string `json:"error"`
			} `json:"turn"`
		}
		if json.Unmarshal(raw, &detail) != nil || !strings.Contains(detail.Turn.Error, "do not close it") {
			s.t.Fatalf("missing failed-checkpoint reason: %s", raw)
		}
		if got := s.file(filepath.Dir(s.shellOut), filepath.Base(s.shellOut)); got != "<nil>\n" {
			s.t.Fatalf("agent chmod did not succeed: %q", got)
		}
	}
	s.session = st.Session
	code, raw = s.x.get("/api/v0/sessions/" + s.session)
	var one struct {
		Session struct {
			Workspace string `json:"workspace"`
		} `json:"session"`
	}
	if code != 200 || json.Unmarshal(raw, &one) != nil || one.Session.Workspace == "" {
		s.t.Fatalf("session: %d %s", code, raw)
	}
	s.workspace = one.Session.Workspace
	return st.Turn
}

func (s *unrecordedCopy) apply(turn string) event.Event {
	s.t.Helper()
	e := s.x.act(s.workspace, "apply", map[string]any{"turn": turn})
	s.evidence("apply", e)
	if e.Applied == nil || e.Applied.Result != "applied" {
		s.t.Fatalf("apply: %+v", e)
	}
	return e
}

// Read the actual put-away decision from the public event stream. A kept
// workspace has no closing event, so waiting for a timeout proves nothing.
func (s *unrecordedCopy) putAway(after event.Event) event.Event {
	s.t.Helper()
	code, raw := s.x.get("/api/v0/sessions/" + s.session + "/events")
	var page struct {
		Store string `json:"store"`
	}
	if code != 200 || json.Unmarshal(raw, &page) != nil || page.Store == "" {
		s.t.Fatalf("event store: %d %s", code, raw)
	}
	req, err := http.NewRequest("GET", s.x.base+"/api/v0/events?store="+page.Store+"&after=0", nil)
	if err != nil {
		s.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+s.x.tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		s.t.Fatalf("event stream: %d", resp.StatusCode)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var e event.Event
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &e); err != nil {
			s.t.Fatal(err)
		}
		if e.Workspace == s.workspace && e.PutAway != nil && e.PutAway.Event == after.ID &&
			(e.Kind == event.WorkspaceKept || e.Kind == event.WorkspaceClosed) {
			s.evidence("put_away", e)
			return e
		}
	}
	s.t.Fatalf("stream ended without the put-away decision: %v", sc.Err())
	return event.Event{}
}

func (s *unrecordedCopy) closed() bool {
	s.t.Helper()
	code, raw := s.x.get("/api/v0/workspaces/" + s.workspace)
	var w struct {
		Closed *time.Time `json:"closed"`
	}
	if code != 200 || json.Unmarshal(raw, &w) != nil {
		s.t.Fatalf("workspace: %d %s", code, raw)
	}
	return w.Closed != nil
}

// Follow the failure's guidance: the person makes the locked folder readable
// before sending another turn. A new sandbox deliberately makes an unreadable
// folder read-only, so asking the next agent to chmod it cannot repair it.
// This changes permissions only; it must not recreate or replace lost edits.
func (s *unrecordedCopy) makeReadable() {
	s.t.Helper()
	dir := filepath.Join(s.copyDir(), "data")
	before, err := os.Stat(dir)
	if os.IsNotExist(err) && s.closed() {
		s.evidence("person_recovery", map[string]any{"copy_absent": true})
		return
	}
	if err != nil {
		s.t.Fatal(err)
	}
	work := s.file(s.copyDir(), "b.txt")
	if err := os.Chmod(dir, 0o755); err != nil {
		s.t.Fatal(err)
	}
	after, err := os.Stat(dir)
	if err != nil || after.Mode().Perm() != 0o755 {
		s.t.Fatalf("person could not make the folder readable: %v", err)
	}
	if s.file(s.copyDir(), "b.txt") != work || s.file(s.copyDir(), "data/seed.sql") != "insert\n" {
		s.t.Fatal("making the folder readable changed its content")
	}
	s.evidence("person_recovery", map[string]any{
		"copy_absent": false, "before_mode": before.Mode().String(),
		"after_mode": after.Mode().String(), "b.txt": work, "seed.sql": "insert\n",
	})
}

func TestUnrecordedCopySurvivesPutAwayAndRestart(t *testing.T) {
	t.Parallel()
	s := newUnrecordedCopy(t, true)
	first := s.turn("t1", "completed")
	s.turn("t2", "failed")
	applied := s.apply(first)
	if s.file(s.copyDir(), "b.txt") != "t2 work\n" || s.closed() {
		t.Fatal("failed turn's work was not in the open copy before restart")
	}
	s.restart(120000) // queue clock, not a wall-clock sleep
	e := s.putAway(applied)
	if e.Kind != event.WorkspaceKept || e.PutAway.Kept != queue.KeptUnapplied || s.closed() {
		t.Errorf("UNRECORDED_PUT_AWAY_LOSS: automatic cleanup did not keep unrecorded work: %+v", e)
	}
	s.evidence("copy_after_put_away", map[string]string{"b.txt": s.file(s.copyDir(), "b.txt")})
	s.makeReadable()
	third := s.turn("t3", "completed")
	s.apply(third)
	got := map[string]string{"a.txt": s.file(s.folder, "a.txt"), "b.txt": s.file(s.folder, "b.txt"), "c.txt": s.file(s.folder, "c.txt")}
	s.evidence("folder_after_recovery", got)
	if got["a.txt"] != "ours\n" || got["c.txt"] != "t3\n" {
		t.Fatalf("recovery did not apply intended work: %v", got)
	}
	if got["b.txt"] != "t2 work\n" {
		t.Errorf("UNRECORDED_RECOVERY_LOSS: b.txt was lost before recovery: %v", got)
	}
}

func TestUnrecordedCopySurvivesLegacySnapshot(t *testing.T) {
	t.Parallel()
	s := newUnrecordedCopy(t, true)
	first := s.turn("t1", "completed")
	failed := s.turn("t2", "failed")
	applied := s.apply(first)

	s.runner.stop()
	s.server.stop()
	// Seed the actual legacy snapshot shape in the control database: the
	// applied baseline is known, but unrecorded does not exist in its JSON.
	rec, err := store.Open(filepath.Join(s.x.serverHome, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	state, err := rec.Applied(ids.WorkspaceID(s.workspace))
	if err != nil {
		rec.Close()
		t.Fatal(err)
	}
	sn := state.Snapshot()
	sn.Unrecorded = nil
	_, err = rec.AppendOnce(event.Event{ID: "evt_ws_" + s.workspace, Kind: event.WorkspaceSnapshot,
		Workspace: s.workspace, Snapshot: &sn, Time: time.Now().UTC()})
	closeErr := rec.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("seed legacy snapshot: %v, close: %v", err, closeErr)
	}
	s.startServer(120000)
	s.startRunner()
	decision := s.putAway(applied)
	if decision.Kind != event.WorkspaceKept || decision.PutAway.Kept != queue.KeptUnapplied ||
		s.closed() || s.file(s.copyDir(), "b.txt") != "t2 work\n" {
		t.Errorf("legacy snapshot lost the only copy of the failed turn: %+v", decision)
	}
	discard := s.x.act(s.workspace, "discard", nil)
	if discard.Kind != event.WorkspaceDiscarded || discard.Discarded == nil ||
		!slices.Contains(discard.Discarded.DroppedTurns, failed) || s.file(s.copyDir(), "b.txt") != "<absent>" {
		t.Fatalf("legacy unrecorded work was not discarded: %+v", discard)
	}
}

func TestUnrecordedCopyFailedPrunePreservesBytes(t *testing.T) {
	t.Parallel()
	s := newUnrecordedCopy(t, false)
	s.apply(s.turn("t1", "completed"))
	failed := s.turn("t2", "failed")
	if got := s.file(s.copyDir(), "b.txt"); got != "t2 work\n" {
		t.Fatalf("unrecorded work before reset: %q", got)
	}

	// A malformed update record fails pruning after reset and clean. Store
	// it in the private Git repo while the real runner is stopped.
	s.runner.stop()
	gitDir := filepath.Join(filepath.Dir(isolation.RecordPath(newCopies(s.runnerHome), s.workspace)), "git")
	git := func(input string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"--git-dir=" + gitDir}, args...)...)
		cmd.Stdin = strings.NewReader(input)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("prepare failed prune: %v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	ref := "refs/agentbus/updates/0123456789abcdef"
	git("", "update-ref", ref, git("not an update record", "hash-object", "-w", "--stdin"))
	s.startRunner()

	e := s.x.act(s.workspace, "discard", nil)
	if got := s.file(s.copyDir(), "b.txt"); got != "t2 work\n" {
		t.Errorf("FAILED_DISCARD_LOST_BYTES: b.txt = %q, want original bytes %q", got, "t2 work\n")
	}
	if e.Kind != event.WorkspaceFailed || e.Failed == nil || e.Failed.Action != "discard" ||
		e.Failed.Error == "" {
		t.Errorf("failed reset did not explain the failure: %+v", e.Failed)
	}
	if got := s.file(s.folder, "a.txt"); got != "ours\n" || s.file(s.folder, "b.txt") != "<absent>" {
		t.Fatalf("reset touched the person's folder: a.txt = %q", got)
	}
	// Retry after removing only the obstruction, without recreating b.txt.
	git("", "update-ref", "-d", ref)
	e = s.x.act(s.workspace, "discard", nil)
	if e.Kind != event.WorkspaceDiscarded || e.Discarded == nil || !slices.Contains(e.Discarded.DroppedTurns, failed) {
		t.Fatalf("retry did not settle the failed turn: %+v", e)
	}
	if got := s.file(s.copyDir(), "b.txt"); got != "<absent>" {
		t.Fatalf("successful retry did not remove b.txt: %q", got)
	}
	s.evidence("failed_prune_then_retry", map[string]any{"retry": e, "b.txt": s.file(s.copyDir(), "b.txt")})
}

// Dmitrii's #383 review: a lost runner cannot publish turn.changed. The
// earlier recorded turn is still appliable, but cannot settle the lost one's
// edits. Waiting on bytes and expiring the queue clock makes the interruption
// deterministic; no elapsed wall-clock time is the assertion.
func TestInterruptedCopyKeepsWorkUntilDiscard(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"put-away", "discard", "changeset"} {
		t.Run(name, func(t *testing.T) {
			cleanup := name != "discard"
			s := newUnrecordedCopy(t, cleanup)
			first := s.turn("t1", "completed")
			t.Cleanup(func() { unrecordedWrite(t, s.folder, "release", "") })
			code, st := s.x.startTurnX(map[string]any{"agent": "claude", "prompt": "interrupted", "session": s.session})
			if code/100 != 2 || st.Turn == "" {
				t.Fatalf("start interrupted turn: %d %+v", code, st)
			}
			waitFor(t, "interrupted turn writes b.txt", func() bool {
				return s.file(s.copyDir(), "b.txt") == "interrupted work\n"
			})
			s.runner.kill()
			s.server.stop()
			// Control renews leases on startup, so merely restarting it with
			// a skew would still wait a real lease. Sweep its actual queue
			// with the existing injected clock while both processes are off.
			rec, err := store.Open(filepath.Join(s.x.serverHome, "events.db"))
			if err != nil {
				t.Fatal(err)
			}
			owner := ids.OwnerID(rec.Owner())
			if err := rec.Close(); err != nil {
				t.Fatal(err)
			}
			now := time.Now().Add(2 * time.Minute)
			q, err := queue.Open(filepath.Join(s.x.serverHome, "jobs.db"), func() time.Time { return now }, owner)
			if err != nil {
				t.Fatal(err)
			}
			expired, sweepErr := q.Sweep()
			closeErr := q.Close()
			if sweepErr != nil || closeErr != nil || expired != 1 {
				t.Fatalf("expire the lost runner: %d, sweep %v, close %v", expired, sweepErr, closeErr)
			}
			s.startServer(120000)
			waitFor(t, "lost runner lease expires", func() bool {
				return s.x.turnState(st.Turn) == "failed"
			})
			code, raw := s.x.get("/api/v0/sessions/" + s.session + "/events")
			var page struct {
				Events []event.Event `json:"events"`
			}
			if code != 200 || json.Unmarshal(raw, &page) != nil {
				t.Fatalf("read interrupted turn events: %d %s", code, raw)
			}
			started := false
			for _, e := range page.Events {
				if e.Turn != st.Turn {
					continue
				}
				started = started || e.Kind == event.TurnStarted
				if e.Kind == event.TurnChanged {
					t.Fatalf("fixture recorded changes before the interruption: %+v", e)
				}
			}
			if !started {
				t.Fatalf("interrupted turn never started: %s", raw)
			}
			// Queue expiry and closing its open run are separate control
			// steps. Wait for the existing lost-runner event before another
			// restart; otherwise the next turn can still see the old hold.
			waitFor(t, "control closes the lost runner's hold", func() bool {
				code, raw := s.x.get("/api/v0/sessions/" + s.session + "/events")
				var page struct {
					Events []event.Event `json:"events"`
				}
				if code != 200 || json.Unmarshal(raw, &page) != nil {
					return false
				}
				for _, e := range page.Events {
					if e.Turn == st.Turn && e.Kind == event.RunEnded && e.Unsettled {
						return true
					}
				}
				return false
			})
			s.startRunner()
			applied := s.apply(first)
			if got := s.file(s.copyDir(), "b.txt"); got != "interrupted work\n" {
				t.Fatalf("Apply t1 lost t2's bytes: %q", got)
			}
			if cleanup {
				s.restart(240000)
				decision := s.putAway(applied)
				if decision.Kind != event.WorkspaceKept || decision.PutAway.Kept != queue.KeptUnapplied ||
					s.closed() || s.file(s.copyDir(), "b.txt") != "interrupted work\n" {
					t.Fatalf("INTERRUPTED_COPY_LOSS: cleanup lost b.txt: %+v, bytes %q", decision, s.file(s.copyDir(), "b.txt"))
				}
			}
			if name == "changeset" {
				// A completed turn records the whole copy, including the
				// interrupted turn's edit, even when it adds no files itself.
				applied = s.apply(s.turn("clean", "completed"))
				s.restart(360000)
				decision := s.putAway(applied)
				if decision.Kind != event.WorkspaceClosed || !s.closed() ||
					s.file(s.folder, "b.txt") != "interrupted work\n" {
					t.Fatalf("later changeset did not recover and settle the work: %+v", decision)
				}
				s.evidence("interrupted_copy_recovered", map[string]any{
					"b.txt_in_folder": s.file(s.folder, "b.txt"), "closed": true,
				})
				return
			}
			code, raw = s.x.post("/api/v0/workspaces/"+s.workspace+"/discard", nil)
			if code != http.StatusAccepted {
				t.Fatalf("INTERRUPTED_DISCARD_NOOP: expected a real queued reset: %d %s", code, raw)
			}
			e := awaitAction(t, s.x.get, s.workspace, code, raw)
			if e.Kind != event.WorkspaceDiscarded || e.Discarded == nil ||
				!slices.Contains(e.Discarded.DroppedTurns, st.Turn) || s.file(s.copyDir(), "b.txt") != "<absent>" {
				t.Fatalf("interrupted edit not discarded: %+v", e)
			}
			s.restart(0)
			// A fresh conversation in the same workspace keeps the fake
			// harness's exact prompt; lost-runner own replay adds a transcript
			// to a resumed prompt. Require a real new edit before applying.
			code, raw = s.x.post("/api/v0/sessions", map[string]any{"workspace": s.workspace})
			var fresh struct {
				Session string `json:"session"`
			}
			if code != http.StatusCreated || json.Unmarshal(raw, &fresh) != nil || fresh.Session == "" {
				t.Fatalf("fresh conversation in the same workspace: %d %s", code, raw)
			}
			s.session = fresh.Session
			s.apply(s.turn("t3", "completed"))
			if got := s.file(s.folder, "b.txt"); got != "<absent>" {
				t.Fatalf("later Apply brought discarded bytes back: %q", got)
			}
			if got := s.file(s.folder, "c.txt"); got != "t3\n" {
				t.Fatalf("later Apply did not write the new turn's edit: %q", got)
			}
			s.evidence("interrupted_copy", map[string]any{
				"turn": st.Turn, "turn_changed": false, "cleanup": cleanup,
				"discard": e, "b.txt_after_later_apply": s.file(s.folder, "b.txt"),
			})
		})
	}
}

func TestUnrecordedCopyCleanPutAway(t *testing.T) {
	t.Parallel()
	s := newUnrecordedCopy(t, true)
	s.turn("t1", "completed")
	clean := s.turn("clean", "completed")
	// A zero-file turn still names the whole copy's changeset. Apply through
	// that latest turn, as the UI's Apply does, before checking cleanup.
	applied := s.apply(clean)
	s.restart(120000)
	e := s.putAway(applied)
	if e.Kind != event.WorkspaceClosed || !s.closed() {
		t.Fatalf("clean applied copy was not put away: %+v", e)
	}
	if _, err := os.Stat(s.copyDir()); !os.IsNotExist(err) {
		t.Fatalf("closed copy remains on disk: %v", err)
	}
	if s.file(s.folder, "a.txt") != "ours\n" {
		t.Fatal("put-away changed the person's applied file")
	}
	s.evidence("clean_control", map[string]any{"closed": true, "copy_absent": true, "a.txt": "ours\n"})
}

func TestUnrecordedCopyDiscardWithoutRestart(t *testing.T) {
	t.Parallel()
	unrecordedDiscard(t, false, false)
}

func TestUnrecordedCopyDiscardSurvivesRestart(t *testing.T) {
	t.Parallel()
	unrecordedDiscard(t, true, false)
}

func TestUnrecordedCopyFailedDiscardRetainsWork(t *testing.T) {
	t.Parallel()
	unrecordedDiscard(t, true, true)
}

func unrecordedDiscard(t *testing.T, restartBefore, obstruct bool) {
	s := newUnrecordedCopy(t, false)
	first := s.turn("t1", "completed")
	s.apply(first)
	second := s.turn("t2", "failed")
	controlPID, runnerPID := s.server.cmd.Process.Pid, s.runner.cmd.Process.Pid
	if restartBefore {
		s.restart(0)
	}
	if s.file(s.copyDir(), "b.txt") != "t2 work\n" {
		t.Fatal("failed turn's work was lost before Discard")
	}
	// The immediate variant keeps Ahmed's original path: Discard is the
	// next action after the failed checkpoint, on the same live processes,
	// without making the folder readable or creating another checkpoint.
	s.evidence("before_discard", map[string]any{
		"restart_before_discard": restartBefore, "b.txt": "t2 work\n",
		"failed_checkpoint_control_pid": controlPID, "failed_checkpoint_runner_pid": runnerPID,
		"control_pid": s.server.cmd.Process.Pid, "runner_pid": s.runner.cmd.Process.Pid,
	})
	if obstruct {
		// Fixture instrumentation: a real nested repository occupies a path the
		// reset must restore to a file. The existing repository guard refuses
		// this before removing work; chmod alone is repaired by Discard.
		inner := filepath.Join(s.copyDir(), "inner")
		if err := os.Remove(inner); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("git", "init", "-q", inner).CombinedOutput(); err != nil {
			t.Fatalf("fixture nested repository: %v %s", err, out)
		}
		code, raw := s.x.post("/api/v0/workspaces/"+s.workspace+"/discard", nil)
		s.evidence("failed_discard_response", map[string]any{"status": code, "body": json.RawMessage(raw)})
		if code == 200 {
			t.Errorf("UNRECORDED_FAILED_DISCARD_NOOP: Discard answered already despite unrecorded work")
		} else {
			e := awaitAction(t, s.x.get, s.workspace, code, raw)
			s.evidence("failed_discard_outcome", e)
			if e.Kind != event.WorkspaceFailed || e.Failed == nil || e.Failed.Action != "discard" || e.Failed.Error == "" {
				t.Fatalf("failed Discard must explain the refusal: %+v", e)
			}
		}
		if s.file(s.copyDir(), "b.txt") != "t2 work\n" {
			t.Fatal("failed Discard removed the work")
		}
		if _, err := os.Stat(filepath.Join(inner, ".git", "HEAD")); err != nil {
			t.Fatalf("failed Discard removed the obstructing repository: %v", err)
		}
		s.evidence("failed_discard_kept", map[string]any{"b.txt": "t2 work\n", "repository_retained": true})
		// Remove only the throwaway obstruction introduced above, without a turn
		// or a checkpoint that could hide whether the failed outcome survived.
		if err := os.RemoveAll(inner); err != nil {
			t.Fatal(err)
		}
		unrecordedWrite(t, s.copyDir(), "inner", "base inner\n")
	}
	code, raw := s.x.post("/api/v0/workspaces/"+s.workspace+"/discard", nil)
	s.evidence("discard_response", map[string]any{"status": code, "body": json.RawMessage(raw)})
	if code == 200 {
		t.Errorf("UNRECORDED_DISCARD_NOOP: Discard answered already despite unrecorded work")
	} else {
		e := awaitAction(t, s.x.get, s.workspace, code, raw)
		s.evidence("discard_outcome", e)
		if e.Kind != event.WorkspaceDiscarded || e.Discarded == nil || !slices.Contains(e.Discarded.DroppedTurns, second) {
			t.Fatalf("Discard must physically reset and name the failed turn: %+v", e)
		}
		if got := s.file(s.copyDir(), "b.txt"); got != "<absent>" {
			t.Fatalf("successful Discard left b.txt: %q", got)
		}
	}
	s.evidence("copy_after_discard", map[string]string{"b.txt": s.file(s.copyDir(), "b.txt")})
	s.restart(0)
	s.makeReadable()
	third := s.turn("t3", "completed")
	s.apply(third)
	got := map[string]string{"a.txt": s.file(s.folder, "a.txt"), "b.txt": s.file(s.folder, "b.txt"), "c.txt": s.file(s.folder, "c.txt"), "inner": s.file(s.folder, "inner")}
	s.evidence("folder_after_discard_restart_apply", got)
	if got["a.txt"] != "ours\n" || got["c.txt"] != "t3\n" || got["inner"] != "base inner\n" {
		t.Fatalf("later Apply changed the wrong content: %v", got)
	}
	if got["b.txt"] != "<absent>" {
		t.Errorf("UNRECORDED_DISCARD_RESURRECTION: later Apply restored discarded b.txt: %v", got)
	}
}
