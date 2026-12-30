package jobs

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/testwait"
)

// bodyWaitServer is a server that gives a runner's large call wait to arrive,
// with a runner that has started a turn of its own: its token and the path of
// the attempt's calls.
func bodyWaitServer(t *testing.T, wait time.Duration) (s *Server, srv *httptest.Server, token, attempt string) {
	t.Helper()
	q, err := openQueue(filepath.Join(t.TempDir(), "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	if s, err = New(Config{Queue: q, TurnKeys: TurnKeysOf(mainTok), EnrollToken: enrollTok, BodyWait: wait}); err != nil {
		t.Fatal(err)
	}
	srv = httptest.NewServer(s)
	t.Cleanup(func() { srv.Close(); q.Close() })
	rn := enroll(t, srv, 1)
	makeJob(t, q, queue.Spec{Harness: "claude", AgentID: "claude", AgentBox: "asker", Folder: "/x", Prompt: "hi"})
	var taken TakenWork
	if code := send(t, srv, rn.Token, "POST", "/api/v0/runner/take", TakeRequest{Protocol: ProtocolVersion, Lane: queue.LaneInteractive}, &taken); code != 200 || taken.Attempt == nil {
		t.Fatalf("take: %d %+v", code, taken)
	}
	attempt = "/api/v0/runner/attempts/" + taken.Attempt.ID + "/"
	if code := send(t, srv, rn.Token, "POST", attempt+"start", AttemptCall{Number: 1, Protocol: ProtocolVersion}, nil); code != 200 {
		t.Fatalf("start: %d", code)
	}
	return s, srv, rn.Token, attempt
}

// A large call cut off on its way decides nothing: control answers 408, and
// takes the finish once it is sent whole. The answer was 400, as for a call
// control had read and refused, so the runner gave up the turn's record or its
// end.
func TestACallCutOffIsNoRefusal(t *testing.T) {
	t.Parallel()
	for how, wait := range map[string]time.Duration{"stalls": time.Millisecond, "ends early": 0} {
		_, srv, token, attempt := bodyWaitServer(t, wait)
		for _, path := range []string{attempt + "record", attempt + "finish", attempt + "calls/" + localCallID} {
			c, err := net.Dial("tcp", srv.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			fmt.Fprintf(c, "POST %s HTTP/1.1\r\nHost: control\r\nAuthorization: Bearer %s\r\nContent-Length: 100\r\n\r\n{", path, token)
			if how == "ends early" {
				c.(*net.TCPConn).CloseWrite()
			}
			// A call that is never cut off is never answered.
			resp, err := http.ReadResponse(bufio.NewReader(c), nil)
			if err != nil {
				t.Fatalf("%s: no answer to a call that %s: %v", path, how, err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusRequestTimeout {
				t.Errorf("%s, a call that %s: %d, want 408", path, how, resp.StatusCode)
			}
		}
		// Whole, it is taken. One cut off again is sent again, as a runner does.
		testwait.Until(t, "the finish to be taken", func() bool {
			return send(t, srv, token, "POST", attempt+"finish", FinishCall{Number: 1, Status: queue.Finished}, nil) == http.StatusOK
		})
	}
}

// localCallID is a local call's id: a large answer of one comes in a call of
// its own (answerLocalCall, up to MaxLocalAnswer).
const localCallID = "lc_0123456789abcdef"

// deadlines notes the read deadlines a handler sets.
type deadlines struct {
	*httptest.ResponseRecorder
	read []time.Time
}

func (d *deadlines) SetReadDeadline(t time.Time) error {
	d.read = append(d.read, t)
	return nil
}

// A call has the time its size needs at the rate the runner gives it by, up to the
// largest: a local call's answer of 4 MiB had 6 minutes, and needs over 8.
func TestALargeCallHasTheTimeItsSizeNeeds(t *testing.T) {
	t.Parallel()
	s, _, token, attempt := bodyWaitServer(t, 0)
	for _, size := range []int64{-1, 2, MaxBody, 4 << 20, MaxLocalAnswer} {
		r := httptest.NewRequest("POST", attempt+"calls/"+localCallID, strings.NewReader("{}"))
		r.ContentLength = size
		r.Header.Set("Authorization", "Bearer "+token)
		w := &deadlines{ResponseRecorder: httptest.NewRecorder()}
		from := time.Now()
		s.ServeHTTP(w, r)
		// The runner's own limit: 45 s, and the body at its rate.
		if need := max(BodyWait, 45*time.Second+time.Duration(size)*time.Second/BodyRate); len(w.read) != 1 || w.read[0].Before(from.Add(need)) {
			t.Errorf("%d bytes may arrive until %v, want %v or more after %v", size, w.read, need, from)
		}
	}
	if got := arrives(BodyWait, 1<<40); got != arrives(BodyWait, MaxLocalAnswer) {
		t.Errorf("a size control never takes is given %v", got)
	}
}

// Only a runner's large calls get BodyWait, and only past the token check: a
// caller with no token holds a connection no longer than the door lets it
// (package api).
func TestOnlyARunnersLargeCallsGetBodyWait(t *testing.T) {
	t.Parallel()
	s, _, token, attempt := bodyWaitServer(t, 0)
	for _, c := range []struct {
		path, who, token string
		want             int
	}{
		{attempt + "record", "its runner", token, 1},
		{attempt + "finish", "its runner", token, 1},
		{attempt + "calls/" + localCallID, "its runner", token, 1},
		{attempt + "heartbeat", "its runner", token, 0},
		{attempt + "record", "no one", "", 0},
		{attempt + "finish", "no runner", "abr_not-a-runner", 0},
	} {
		r := httptest.NewRequest("POST", c.path, strings.NewReader("{}"))
		r.Header.Set("Authorization", "Bearer "+c.token)
		w := &deadlines{ResponseRecorder: httptest.NewRecorder()}
		from := time.Now()
		s.ServeHTTP(w, r)
		to := time.Now()
		if len(w.read) != c.want {
			t.Errorf("%s from %s set %d read deadlines, want %d", c.path, c.who, len(w.read), c.want)
			continue
		}
		if c.want == 1 && (w.read[0].Before(from.Add(BodyWait)) || w.read[0].After(to.Add(BodyWait))) {
			t.Errorf("%s may arrive until %v, want %v after %v", c.path, w.read[0], BodyWait, from)
		}
	}
}
