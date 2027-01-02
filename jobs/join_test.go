package jobs

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/queue"
)

// movedClock is a time the test moves.
type movedClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *movedClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *movedClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// loginEnv is a jobs server on a queue file at path, with a clock.
func loginEnv(t *testing.T, path string, c *movedClock) (*httptest.Server, *Server, *queue.Queue) {
	t.Helper()
	q, err := openQueue(path, c.now, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Queue: q, TurnKeys: TurnKeysOf(mainTok), EnrollToken: enrollTok, MaxWait: 50 * time.Millisecond, Control: testControl})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(func() { srv.Close(); q.Close() })
	return srv, s, q
}

func newClock() *movedClock { return &movedClock{t: time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)} }

// joinBody is what agentbus join sends for testConnector.
func joinBody(code string) JoinRequest {
	return JoinRequest{JoinCode: code, EnrollRequest: EnrollRequest{Name: "laptop", Protocol: ProtocolVersion, Capabilities: &queue.Capabilities{OS: "linux", Machine: testConnector}}}
}

// joined is testConnector, joined with a code.
func joined(t *testing.T, srv *httptest.Server, s *Server) Enrolled {
	t.Helper()
	var in Enrolled
	if code := send(t, srv, "", "POST", "/api/v0/runner/join", joinBody(s.NewJoinCode(nil, "")), &in); code != 201 {
		t.Fatalf("join: %d", code)
	}
	if !strings.HasPrefix(in.Token, runnerTokenPrefix) || in.Runner.MachineID() != testConnector || in.Heartbeat == 0 || in.Lease == 0 {
		t.Fatalf("join's answer: runner %+v, heartbeat %d, lease %d", in.Runner, in.Heartbeat, in.Lease)
	}
	return in
}

// A code is the only way in. Without one nothing is kept of a machine that asks,
// however often it does, and the answer says where a code is made. What the
// request lacks is said before the code is used up.
func TestNoMachineJoinsWithoutACode(t *testing.T) {
	srv, s, q := loginEnv(t, filepath.Join(t.TempDir(), "jobs.db"), newClock())
	for range 30 {
		var no JobError
		if code := send(t, srv, "", "POST", "/api/v0/runner/join", joinBody(""), &no); code != 400 {
			t.Fatalf("with no code: %d, want 400", code)
		}
	}
	if code := send(t, srv, "", "POST", "/api/v0/runner/join", joinBody("abe_wrong"), nil); code != 401 {
		t.Fatalf("with a wrong code: %d, want 401", code)
	}
	join := s.NewJoinCode(nil, "")
	for what, change := range map[string]func(*JoinRequest){
		"a name with a line in it":       func(b *JoinRequest) { b.Name = "bad\nname" },
		"a name with a bell":             func(b *JoinRequest) { b.Name = "bell\x07" },
		"no machine":                     func(b *JoinRequest) { b.Capabilities = nil },
		"an address no command may hold": func(b *JoinRequest) { b.Server = "https://bus/`id`" },
		"an older protocol":              func(b *JoinRequest) { b.Protocol = MinProtocol - 1 },
	} {
		b := joinBody(join)
		change(&b)
		if code := send(t, srv, "", "POST", "/api/v0/runner/join", b, nil); code != 400 {
			t.Errorf("%s: %d, want 400", what, code)
		}
	}
	if rs, _ := q.Runners(queue.DefaultTeam); len(rs) != 0 {
		t.Fatalf("runners: %v", rs)
	}
	if code := send(t, srv, "", "POST", "/api/v0/runner/join", joinBody(join), nil); code != 201 {
		t.Errorf("the code after requests that were not well formed: %d, want 201", code)
	}
	for _, method := range []string{"POST", "GET", "DELETE"} {
		if code := send(t, srv, "", method, "/api/v0/runner/login", nil, nil); code != 404 {
			t.Errorf("%s the way in before 0.8.1: %d, want 404", method, code)
		}
	}
}

// A machine that joined takes work at once, and after a restart of control.
func TestAJoinedMachineSurvivesARestart(t *testing.T) {
	c := newClock()
	path := filepath.Join(t.TempDir(), "jobs.db")
	srv, s, q := loginEnv(t, path, c)
	l := joined(t, srv, s)
	makeJob(t, q, queue.Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", Prompt: "hi"})
	var tw TakenWork
	if code := send(t, srv, l.Token, "POST", "/api/v0/runner/take", TakeRequest{Protocol: ProtocolVersion, Lane: queue.LaneInteractive}, &tw); code != 200 || tw.Job == nil {
		t.Fatalf("take: %d %+v", code, tw)
	}
	srv.Close()
	q.Close()

	srv2, _, _ := loginEnv(t, path, c)
	if code := send(t, srv2, l.Token, "POST", "/api/v0/runner/heartbeat", RunnerBeat{Protocol: ProtocolVersion, Capacity: 1}, nil); code != 200 {
		t.Fatalf("heartbeat after restart: %d", code)
	}
}

// A removed runner's token works no more and it leaves the list; its row,
// and so its jobs' history, stays. An online runner is not removed.
func TestRemoveRunner(t *testing.T) {
	c := newClock()
	srv, s, q := loginEnv(t, filepath.Join(t.TempDir(), "jobs.db"), c)
	const other = "con_00000000000000cc"
	e := enrollOn(t, srv, 1, other)
	l := joined(t, srv, s)
	if code := send(t, srv, l.Token, "POST", "/api/v0/runner/heartbeat", RunnerBeat{Protocol: ProtocolVersion, Capacity: 1}, nil); code != 200 {
		t.Fatalf("heartbeat: %d", code)
	}
	if err := s.RemoveRunner(testConnector); !errors.Is(err, queue.ErrRunnerOnline) {
		t.Fatalf("remove online: %v", err)
	}
	c.add(2 * queue.RunnerFresh)
	// A runner's sign-in id names no machine.
	if err := s.RemoveRunner(e.Runner.ID); !errors.Is(err, queue.ErrNotFound) {
		t.Fatalf("remove by the sign-in id: %v", err)
	}
	for _, id := range []string{testConnector, other} {
		if err := s.RemoveRunner(id); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RemoveRunner(testConnector); !errors.Is(err, queue.ErrNotFound) {
		t.Fatalf("removed twice: %v", err)
	}
	for _, tok := range []string{e.Token, l.Token} {
		if code := send(t, srv, tok, "POST", "/api/v0/runner/heartbeat", RunnerBeat{Protocol: ProtocolVersion, Capacity: 1}, nil); code != 401 {
			t.Fatalf("heartbeat after removal: %d", code)
		}
	}
	if rs, _ := q.Runners(queue.DefaultTeam); len(rs) != 0 {
		t.Fatalf("listed: %v", rs)
	}
	if _, err := q.GetRunner(queue.DefaultTeam, e.Runner.ID); err != nil {
		t.Fatalf("the removed runner's row is gone: %v", err)
	}
}

// The enrollment token still adds a runner at once.
func TestEnrollTokenStillWorks(t *testing.T) {
	srv, _, q := loginEnv(t, filepath.Join(t.TempDir(), "jobs.db"), newClock())
	e := enroll(t, srv, 1)
	makeJob(t, q, queue.Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", Prompt: "hi"})
	var tw TakenWork
	if code := send(t, srv, e.Token, "POST", "/api/v0/runner/take", TakeRequest{Protocol: ProtocolVersion, Lane: queue.LaneInteractive}, &tw); code != 200 || tw.Job == nil {
		t.Fatalf("take: %d", code)
	}
}

// A name that could hide or forge text on the Machines page is refused on both
// ways in, before the join code or the enrollment token is used up.
func TestRunnerNameCharacters(t *testing.T) {
	srv, s, _ := loginEnv(t, filepath.Join(t.TempDir(), "jobs.db"), newClock())
	join := s.NewJoinCode(nil, "")
	for _, name := range []string{
		"bad\nname", "bell\x07", "esc\x1b[31m", "nul\x00", "del\x7f", "tab\tname",
		"c1\u009b31m", "nel\u0085line", "osc\u009d0;fake",
		"ls\u2028line", "ps\u2029para",
		"rlo\u202efake", "lre\u202afake\u202c", "iso\u2066fake\u2069", "alm\u061c", "lrm\u200e", "rlm\u200f",
		"   ", "\u00a0",
		"zwsp\u200bname", "\u2060", "wj\u2060name", "bom\ufeffname",
		"b\xff", // sent as U+FFFD
	} {
		b := joinBody(join)
		b.Name = name
		if code := send(t, srv, "", "POST", "/api/v0/runner/join", b, nil); code != 400 {
			t.Errorf("join as %q: %d, want 400", name, code)
		}
		if code := send(t, srv, enrollTok, "POST", "/api/v0/runner/register", EnrollRequest{Name: name, Protocol: ProtocolVersion}, nil); code != 400 {
			t.Errorf("register as %q: %d, want 400", name, code)
		}
	}
	// The raw byte, which json.Marshal never sends.
	resp, err := http.Post(srv.URL+"/api/v0/runner/join", "application/json", strings.NewReader(
		fmt.Sprintf("{\"name\":\"b\xff\",\"protocol\":%d,\"join_code\":%q,\"capabilities\":{\"machine\":%q}}", ProtocolVersion, join, testConnector)))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Errorf("join with a raw invalid byte: %d, want 400", resp.StatusCode)
	}

	for i, name := range []string{"laptop-01", "studio mac", "🖥️-mac", "👨\u200d👩\u200d👧-mac", "خادم-1"} {
		b := joinBody(join)
		if i > 0 {
			b.JoinCode = s.NewJoinCode(nil, "")
		}
		b.Name, b.Capabilities.Machine = name, fmt.Sprintf("con_%016x", i+1)
		if code := send(t, srv, "", "POST", "/api/v0/runner/join", b, nil); code != 201 {
			t.Errorf("join as %q: %d, want 201", name, code)
		}
	}
	if code := send(t, srv, enrollTok, "POST", "/api/v0/runner/register", EnrollRequest{Name: "studio mac", Protocol: ProtocolVersion}, nil); code != 201 {
		t.Errorf("register after the refused names: %d, want 201", code)
	}
}
