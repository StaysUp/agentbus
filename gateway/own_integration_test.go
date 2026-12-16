//go:build integration

package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/adapter/gemini"
	"github.com/staysup/agentbus/adapter/openai"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/testwait"
)

// An own-login call holds its turn open from the gateway's entrance, before
// its body is read: a turn's end stored while the body is still coming would
// be stored before the call's events (found in review, 2026-12-03).
func TestOwnLoginCallHoldsItsTurnWhileItsBodyComes(t *testing.T) {
	relay := newHop(t, "application/json", anthReply, nil)
	vendor := newHop(t, "application/json", anthReply, nil)
	srv, _, g := ownGateway(t, anthropic.Adapter{}, "claude", relay, vendor, true)
	pr, pw := io.Pipe()
	req, _ := http.NewRequest("POST", srv.URL+"/s/s1/t/t_own/v1/messages", pr)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+ownCred)
	done := make(chan int, 1)
	go func() {
		resp, err := rawClient().Do(req)
		if err != nil {
			done <- 0
			return
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		done <- resp.StatusCode
	}()
	half := len(anthRequest) / 2
	if _, err := io.WriteString(pw, anthRequest[:half]); err != nil {
		t.Fatal(err)
	}
	// The gateway has the call's headers, not its whole body: the call holds
	// its turn open, so a settle gives up.
	testwait.Until(t, "the call to hold its turn open", func() bool {
		g.openMu.Lock()
		defer g.openMu.Unlock()
		return g.open[turnKey{"s1", "t_own"}] > 0
	})
	if g.Settle("s1", "t_own", 300*time.Millisecond) {
		t.Fatal("the turn settled while its call's body was still coming")
	}
	io.WriteString(pw, strings.TrimPrefix(anthRequest, anthRequest[:half]))
	pw.Close()
	if st := <-done; st != 200 {
		t.Fatalf("status %d", st)
	}
	if !g.Settle("s1", "t_own", time.Hour) {
		t.Fatal("the turn did not settle once its call ended")
	}
}

// A call is held open before the gateway asks whether its turn is on its own
// login, so a settle that starts after the question waits for the call: the
// runner closes the turn's own login when its agent ends, then settles, and
// no call let through before the close can reach the vendor after the settle
// (review t_efa3bbead6fe2aff P1: an ended turn still let calls through).
func TestOwnLoginCallHeldBeforeItIsAsked(t *testing.T) {
	relay := newHop(t, "application/json", anthReply, nil)
	vendor := newHop(t, "application/json", anthReply, nil)
	ru, _ := url.Parse(relay.URL + "/relay/x")
	vu, _ := url.Parse(vendor.URL)
	sink := &rememberedSink{t: t}
	g := New(ru, anthropic.Adapter{}, sink)
	g.SendExchange()
	asked, proceed := make(chan struct{}), make(chan struct{})
	var once sync.Once
	g.SetCredential(Credential{
		Turn: func(*http.Request, string, string) *Refusal {
			return &Refusal{Status: http.StatusUnauthorized, ContentType: "application/json", Body: []byte(`{"error":"no turn"}`)}
		},
		Read: func(*http.Request) (func(http.Header), Signin, *Refusal) { return nil, Signin{}, nil },
		Own: func(session, turn string) (Signin, bool) {
			once.Do(func() { close(asked) })
			<-proceed
			return Signin{Subscription: "claude"}, true
		},
	})
	g.SetOwnLogin(vu)
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)
	t.Cleanup(g.Close)
	// The worker reports its status, or 0 on a failed request: t.Fatal
	// belongs on the test's own goroutine.
	done := make(chan int, 1)
	go func() {
		req, _ := http.NewRequest("POST", srv.URL+"/s/s1/t/t_own/v1/messages", strings.NewReader(anthRequest))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+ownCred)
		resp, err := rawClient().Do(req)
		if err != nil {
			done <- 0
			return
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		done <- resp.StatusCode
	}()
	<-asked
	// The question is being answered: a settle now must wait for the call.
	if g.Settle("s1", "t_own", 200*time.Millisecond) {
		close(proceed)
		<-done
		t.Fatal("the turn settled while its call was being let through")
	}
	close(proceed)
	if st := <-done; st != 200 {
		t.Fatalf("status %d", st)
	}
	if !g.Settle("s1", "t_own", 3*time.Second) {
		t.Fatal("the turn did not settle")
	}
}

// An own-login turn's call goes to the vendor with the tool's own credential,
// never to control's relay, and with no exchange header; this gateway
// records it once, in the turn, with its plan reading keyed by the account,
// in the turn too so the runner forwards it. The credential is remembered
// before the first event is written, and no event holds it.
func TestOwnLoginCallGoesToTheVendorAndIsRecordedHere(t *testing.T) {
	h := claudePlanHeaders("0.25")
	h.Set("X-Codex-Primary-Used-Percent", "90")
	relay := newHop(t, "application/json", anthReply, nil)
	vendor := newHop(t, "application/json", anthReply, h)
	srv, sink, g := ownGateway(t, anthropic.Adapter{}, "claude", relay, vendor, true)
	sink.cred = ownCred

	if st := ownPost(t, srv, "/s/s1/t/t_own/v1/messages", ownCred, anthRequest); st != 200 {
		t.Fatalf("status %d", st)
	}
	if !g.Settle("s1", "t_own", 3*time.Second) {
		t.Fatal("the turn did not settle")
	}
	evs := sink.mem.Events()

	if n := len(relay.got()); n != 0 {
		t.Errorf("control's relay got %d calls of an own-login turn", n)
	}
	got := vendor.got()
	if len(got) != 1 {
		t.Fatalf("the vendor got %d calls, want 1", len(got))
	}
	if got[0].Get("Authorization") != "Bearer "+ownCred {
		t.Errorf("the vendor did not get the tool's own credential")
	}
	if got[0].Get(ExchangeHeader) != "" {
		t.Errorf("the vendor got the exchange header")
	}

	kinds := map[event.Kind]int{}
	for _, e := range evs {
		kinds[e.Kind]++
		if e.Session != "s1" || e.Turn != "t_own" {
			t.Errorf("%s in session %q turn %q", e.Kind, e.Session, e.Turn)
		}
	}
	if kinds[event.ModelRequested] != 1 || kinds[event.ModelResponded] != 1 || kinds[event.PlanUsage] != 1 {
		t.Fatalf("events %v, want one model.requested, model.responded and plan.usage", kinds)
	}
	for _, e := range evs {
		if e.Kind == event.PlanUsage {
			p := e.Plan
			if p.Subscription != "claude" || p.Account != ownAccount || p.Connection != "" || p.Window != "7d" || p.UsedPercent != 25 {
				t.Errorf("plan %+v", p)
			}
		}
	}
	b, _ := json.Marshal(evs)
	if strings.Contains(string(b), "OWNLOGIN") {
		t.Errorf("an event holds the own login's credential")
	}
}

// The quota call the turn's entry names (agy's) is recorded and read on the
// tool's own login too, into readings in the turn.
func TestOwnLoginReadsTheEntrysQuotaCall(t *testing.T) {
	relay := newHop(t, "application/json", paradevAgyQuota, nil)
	vendor := newHop(t, "application/json", paradevAgyQuota, nil)
	srv, sink, g := ownGateway(t, gemini.Adapter{}, "agy", relay, vendor, true)
	if st := ownPost(t, srv, "/s/s1/t/t_own/v1internal:retrieveUserQuotaSummary", ownCred, "{}"); st != 200 {
		t.Fatalf("status %d", st)
	}
	if !g.Settle("s1", "t_own", 3*time.Second) {
		t.Fatal("the turn did not settle")
	}
	evs := sink.mem.Events()
	var plans, called int
	for _, e := range evs {
		switch e.Kind {
		case event.PlanUsage:
			plans++
			if e.Session != "s1" || e.Turn != "t_own" || e.Plan.Subscription != "agy" || e.Plan.Account != ownAccount {
				t.Errorf("plan.usage %+v %+v", e, e.Plan)
			}
		case event.VendorCalled:
			called++
		}
	}
	if plans != 5 || called != 1 || len(relay.got()) != 0 || len(vendor.got()) != 1 {
		t.Errorf("plans %d, vendor.called %d, relay %d, vendor %d", plans, called, len(relay.got()), len(vendor.got()))
	}
}

// An own-login call on a path the adapter does not record goes nowhere: it is
// refused with 403 and recorded as call.refused in its turn, as control's
// relay refuses one (review t_bdc2e8b26a83de87 P1: codex's
// /backend-api/codex/responses/compact reached the vendor on the tool's own
// login, and no gateway recorded it).
func TestOwnLoginUnrecordedPathIsRefusedAndRecorded(t *testing.T) {
	relay := newHop(t, "application/json", codexReplyForOwn, nil)
	vendor := newHop(t, "application/json", codexReplyForOwn, nil)
	srv, sink, g := ownGateway(t, openai.Adapter{}, "codex", relay, vendor, true)
	if st := ownPost(t, srv, "/s/s1/t/t_own/backend-api/codex/responses/compact", ownCred, `{"model":"gpt-x","input":[]}`); st != http.StatusForbidden {
		t.Fatalf("status %d, want 403", st)
	}
	if !g.Settle("s1", "t_own", 3*time.Second) {
		t.Fatal("the turn did not settle")
	}
	if n := len(vendor.got()) + len(relay.got()); n != 0 {
		t.Fatalf("the call reached a hop %d times", n)
	}
	evs := sink.mem.Events()
	if len(evs) != 1 || evs[0].Kind != event.CallRefused || evs[0].Session != "s1" || evs[0].Turn != "t_own" ||
		evs[0].Call != "POST /backend-api/codex/responses/compact" || evs[0].Status != http.StatusForbidden {
		t.Fatalf("events %+v", evs)
	}
	// The model-call path of the same turn still goes to the vendor.
	if st := ownPost(t, srv, "/s/s1/t/t_own/backend-api/codex/responses", ownCred, `{"model":"gpt-x","input":[]}`); st != 200 || len(vendor.got()) != 1 {
		t.Fatalf("the model call: status %d, vendor %d", st, len(vendor.got()))
	}
}

// Claude's startup quota check inside an own-login run is recorded here as a
// probe: no turn of its own, the run named as run (event.Event Run), so the
// runner sends it with the run's record (review t_efa3bbead6fe2aff P1: the
// probe's events had no turn and stayed on the runner).
func TestOwnLoginProbeNamesItsRun(t *testing.T) {
	relay := newHop(t, "application/json", anthReply, nil)
	vendor := newHop(t, "application/json", anthReply, nil)
	srv, sink, g := ownGateway(t, anthropic.Adapter{}, "claude", relay, vendor, true)
	quota := `{"model":"claude-x","max_tokens":1,"messages":[{"role":"user","content":"quota"}],"metadata":{}}`
	if st := ownPost(t, srv, "/s/s1/t/t_own/v1/messages", ownCred, quota); st != 200 {
		t.Fatalf("status %d", st)
	}
	if !g.Settle("s1", "t_own", 3*time.Second) {
		t.Fatal("the turn did not settle")
	}
	if len(vendor.got()) != 1 || len(relay.got()) != 0 {
		t.Fatalf("vendor %d, relay %d", len(vendor.got()), len(relay.got()))
	}
	evs := sink.mem.Events()
	if len(evs) == 0 {
		t.Fatal("no events")
	}
	for _, e := range evs {
		if !e.Probe || e.Turn != "" || e.Run != "t_own" || e.Session != "s1" {
			t.Errorf("%s: probe %v turn %q run %q session %q", e.Kind, e.Probe, e.Turn, e.Run, e.Session)
		}
	}
}
