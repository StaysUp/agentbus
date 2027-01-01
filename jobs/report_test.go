package jobs

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/queue"
)

// raw sends body as it is and answers the status and the reply.
func raw(t *testing.T, url, tok, path, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", url+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestReviewStartProtocol(t *testing.T) {
	t.Parallel()
	for body, want := range map[string]bool{
		`{"number":1}`:               false,
		`{"number":1,"protocol":28}`: false,
		`{"number":1,"protocol":29}`: true,
	} {
		var b AttemptCall
		if err := json.Unmarshal([]byte(body), &b); err != nil {
			t.Fatal(err)
		}
		if b.canReview() != want {
			t.Errorf("start %s: can review = %v, want %v", body, b.canReview(), want)
		}
	}
}

// The heartbeat of protocol 9: control hands out the probe interval, asks for
// a report it does not hold, refuses an older generation with the one it
// holds (409), and refuses a row named outside the registry and CUSTOM_.
func TestRunnerReportProtocol(t *testing.T) {
	srv, q := newServerQ(t)
	e := enroll(t, srv, 2)
	if e.ProbeMS != harness.ProbeEvery.Milliseconds() {
		t.Fatalf("enroll gave probe_ms %d", e.ProbeMS)
	}
	beat := func(b RunnerBeat) (int, string) {
		b.Protocol, b.Capacity, b.Probed = ProtocolVersion, 2, true
		body, _ := json.Marshal(b)
		return raw(t, srv.URL, e.Token, "/api/v0/runner/heartbeat", string(body))
	}
	reply := func(code int, body string) RunnerBeatReply {
		t.Helper()
		var r RunnerBeatReply
		if code != 200 || json.Unmarshal([]byte(body), &r) != nil {
			t.Fatalf("heartbeat: %d %s", code, body)
		}
		return r
	}
	caps := func(login harness.LoginState) *queue.Capabilities {
		return &queue.Capabilities{OS: "linux", CLIs: []harness.Report{{Name: "claude", Installed: true, Login: login}}}
	}

	if r := reply(beat(RunnerBeat{Generation: 1})); !r.Report || r.Generation != 0 || r.ProbeMS != harness.ProbeEvery.Milliseconds() {
		t.Fatalf("a beat of a generation control does not hold: %+v", r)
	}
	if r := reply(beat(RunnerBeat{Generation: 2, Capabilities: caps(harness.LoginYes)})); r.Report || r.Generation != 2 {
		t.Fatalf("a report: %+v", r)
	}
	code, body := beat(RunnerBeat{Generation: 1, Capabilities: caps(harness.LoginNo)})
	var stale StaleReport
	if code != http.StatusConflict || json.Unmarshal([]byte(body), &stale) != nil || stale.Generation != 2 {
		t.Fatalf("an older report: %d %s", code, body)
	}
	if rn, _ := q.GetRunner(queue.DefaultTeam, e.Runner.ID); rn.Caps.CLIs[0].Login != harness.LoginYes {
		t.Fatalf("an older report was kept: %+v", rn.Caps.CLIs)
	}
	bad := &queue.Capabilities{CLIs: []harness.Report{{Name: "my-tool", Installed: true, Login: harness.LoginYes}}}
	if code, body := beat(RunnerBeat{Generation: 3, Capabilities: bad}); code != 400 || !strings.Contains(body, "harness registry") {
		t.Fatalf("a row outside the registry: %d %s", code, body)
	}
	if code, _ := beat(RunnerBeat{Capabilities: caps(harness.LoginYes)}); code != 400 {
		t.Fatalf("a report with no generation: %d", code)
	}
}

// A take in another protocol's shape is refused for its protocol, not for
// its shape. A protocol 5 runner sent folders on its folder takes, a field
// protocol 6 replaced with lane, and was told its body was wrong while its
// turn takes were told the protocol (#164).
func TestOlderRunnerTakeWithARemovedField(t *testing.T) {
	srv, q := newServerQ(t)
	e := enroll(t, srv, 1)
	code, body := raw(t, srv.URL, e.Token, "/api/v0/runner/take", `{"wait_ms":0,"protocol":5,"folders":true}`)
	if code != 400 || !strings.Contains(body, protocolWhy) {
		t.Fatalf("take of protocol 5 with folders: %d %s", code, body)
	}
	// The removed field changes what the take records no more than what it answers.
	rn, err := q.GetRunner(queue.DefaultTeam, e.Runner.ID)
	if err != nil || rn.Protocol != 5 || rn.ProtocolAt.IsZero() {
		t.Fatalf("the refusal is not on the row: %+v %v", rn, err)
	}
}

// A runner of protocol 8 is refused at register and take with a plain
// sentence; its heartbeat keeps it seen, and the refusal is kept on its row.
// Its body is not read as protocol 9's: an 8 runner's report has harnesses.
func TestOlderRunnerRefused(t *testing.T) {
	srv, q := newServerQ(t)
	code, body := raw(t, srv.URL, enrollTok, "/api/v0/runner/register",
		`{"name":"old","capacity":1,"protocol":8,"capabilities":{"harnesses":[{"name":"claude","found":true,"signed_in":true}]}}`)
	if code != 400 || !strings.Contains(body, protocolWhy) {
		t.Fatalf("register of protocol 8: %d %s", code, body)
	}
	e := enroll(t, srv, 1)
	if code, body := raw(t, srv.URL, e.Token, "/api/v0/runner/take", `{"wait_ms":0,"protocol":8,"lane":"interactive"}`); code != 400 {
		t.Fatalf("take of protocol 8: %d %s", code, body)
	}
	// Its heartbeat, which names no protocol, keeps it seen and the refusal on.
	code, body = raw(t, srv.URL, e.Token, "/api/v0/runner/heartbeat",
		`{"capacity":1,"capabilities":{"harnesses":[{"name":"claude","found":true,"signed_in":true}]}}`)
	if code != 200 {
		t.Fatalf("heartbeat of protocol 8: %d %s", code, body)
	}
	if code, body := raw(t, srv.URL, e.Token, "/api/v0/runner/heartbeat", `null`); code != 400 {
		t.Fatalf("a heartbeat of null: %d %s", code, body)
	}
	if rn, _ := q.GetRunner(queue.DefaultTeam, e.Runner.ID); rn.Protocol != 8 {
		t.Fatalf("null was read as a protocol: %+v", rn)
	}
	code, body = raw(t, srv.URL, e.Token, "/api/v0/runner/take", `{"wait_ms":0,"protocol":8,"lane":"interactive"}`)
	if code != 400 || !strings.Contains(body, protocolWhy) {
		t.Fatalf("take of protocol 8: %d %s", code, body)
	}
	rn, err := q.GetRunner(queue.DefaultTeam, e.Runner.ID)
	if err != nil || rn.Protocol != 8 || rn.ProtocolAt.IsZero() {
		t.Fatalf("the refusal is not on the row: %+v %v", rn, err)
	}
	// The same release again ends it.
	if code := send(t, srv, e.Token, "POST", "/api/v0/runner/take", TakeRequest{Protocol: ProtocolVersion, Lane: queue.LaneInteractive}, nil); code != 204 {
		t.Fatalf("take of protocol 9: %d", code)
	}
	if rn, _ := q.GetRunner(queue.DefaultTeam, e.Runner.ID); rn.Protocol != 0 {
		t.Fatalf("the refusal stayed: %+v", rn)
	}
}

// A take that names no protocol: the field absent is not the value null,
// which decodeRunner refuses, and not control's protocol either. It is
// refused at 0, and the refusal kept on the row must read as one: a runner
// control takes no work from cannot go on reading as a runner whose report
// holds.
func TestTakeNamingNoProtocolKeepsAReadableRefusal(t *testing.T) {
	srv, q := newServerQ(t)
	e := enroll(t, srv, 1)
	beat, _ := json.Marshal(RunnerBeat{Protocol: ProtocolVersion, Capacity: 1, Probed: true, Generation: 1,
		Capabilities: &queue.Capabilities{OS: "linux", CLIs: []harness.Report{{Name: "claude", Installed: true, Login: harness.LoginYes}}}})
	if code, body := raw(t, srv.URL, e.Token, "/api/v0/runner/heartbeat", string(beat)); code != 200 {
		t.Fatalf("its report: %d %s", code, body)
	}
	code, body := raw(t, srv.URL, e.Token, "/api/v0/runner/take", `{"wait_ms":0,"lane":"interactive"}`)
	if code != 400 || !strings.Contains(body, protocolWhy) {
		t.Fatalf("a take naming no protocol: %d %s", code, body)
	}
	rn, err := q.GetRunner(queue.DefaultTeam, e.Runner.ID)
	if err != nil || rn.ProtocolAt.IsZero() {
		t.Fatalf("the refusal is not on the row: %+v %v", rn, err)
	}
	now := time.Now()
	reason, _ := rn.ReportState(now)
	rd := rn.ReadCLI("claude", now)
	if reason != queue.ReasonOlderAgentBus || rd.Login != harness.LoginUnknown {
		t.Fatalf("after a take naming no protocol: report state %q and claude %v, want %q and %v",
			reason, rd.Login, queue.ReasonOlderAgentBus, harness.LoginUnknown)
	}
}
