//go:build integration

package main

// 0.6.11 slice 4, across processes: control (agentbus server) runs plan turns
// on each tool's own login (AGENTBUS_TEST_OWN_LOGIN), and a separate runner
// process runs them. An own-login turn's call goes from the runner's gateway
// to the vendor on the tool's own login on the runner's machine, never
// through control's relay; the runner records it and sends it to control with
// the turn, cost and plan reading included. A key turn on the same runner
// still goes through the relay, which adds control's key and records it. Each
// call is in control's record exactly once.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
)

func TestXProcOwnLoginTurnRecordedByItsRunner(t *testing.T) {
	const (
		ownToken = "sk-ant-oat01-RUNNER-OWN-LOGIN-FAKE-0123456789"
		orKey    = "sk-or-v1-CONTROL-KEY-FAKE-0123456789"
		reqBody  = `{"model":"claude-haiku-5-5","messages":[{"role":"user","content":"fake turn"}]}`
		// Claude Code's startup quota check: a probe, no turn of its own.
		quotaBody = `{"model":"claude-haiku-5-5","max_tokens":1,"messages":[{"role":"user","content":"quota"}],"metadata":{}}`
		reply     = `{"type":"message","model":"claude-haiku-5-5","role":"assistant","content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn","usage":{"input_tokens":30,"output_tokens":10}}`
	)
	var mu sync.Mutex
	var hits []string // "path auth" per call
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body)
		mu.Lock()
		hits = append(hits, r.URL.Path+" "+r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Anthropic-Ratelimit-Unified-7d-Utilization", "0.42")
		w.Header().Set("Anthropic-Ratelimit-Unified-7d-Status", "allowed")
		w.Header().Set("X-Codex-Primary-Used-Percent", "99")
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, reply)
	}))
	t.Cleanup(vendor.Close)
	snap := func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), hits...) }

	folder := t.TempDir()
	x := startServerEnv(t, []string{"AGENTBUS_TEST_OWN_LOGIN=1", "AGENTBUS_TEST_UPSTREAM=" + vendor.URL,
		"AGENTBUS_TEST_OPENROUTER_UPSTREAM=" + vendor.URL, "AB_TEST_OR_KEY=" + orKey}, "claude")
	// The runner's machine: its own claude login (the token claude reads,
	// and a status command that says logged in and names an account), and
	// the vendor its own-login calls go to.
	x.setAgentEnv("AGENTBUS_TEST_UPSTREAM="+vendor.URL, "CLAUDE_CODE_OAUTH_TOKEN="+ownToken,
		"AGENTBUS_FAKE_AUTH_EXIT=0", `AGENTBUS_FAKE_BODIES={"*":[`+strconv.Quote(quotaBody)+`,`+strconv.Quote(reqBody)+`]}`)
	x.addRunner("r", folder)
	fs := x.folders()
	// A plan reading is keyed by the account the runner's latest probe read:
	// the first probe must be in before the turn.
	waitForN(t, "the runner's first probe", 20*time.Second, func() bool {
		r, ok := x.runnerNamed("r")
		login, _ := r.login("claude")
		return ok && login == "yes"
	})

	run := func(body map[string]any) (session, turn string) {
		body["folder_ref"], body["machine"], body["prompt"], body["isolate"] = fs[0].Ref, fs[0].Machine, "hi", false
		code, st := x.startTurnX(body)
		if code/100 != 2 || st.Turn == "" {
			t.Fatalf("start %v: %d %+v", body, code, st)
		}
		var state, why string
		waitForN(t, "the turn ends", 60*time.Second, func() bool {
			state, why = x.turnOf(st.Turn)
			return state != "running" && state != "queued" && state != ""
		})
		if state != "finished" {
			t.Fatalf("the turn ended %s (%s)", state, why)
		}
		return st.Session, st.Turn
	}

	// A plan turn: on the runner's own login, straight to the vendor.
	ownSession, ownTurn := run(map[string]any{"agent": "claude"})
	if got := snap(); len(got) != 2 || got[0] != "/v1/messages Bearer "+ownToken || got[1] != got[0] {
		t.Fatalf("the vendor saw %v, want the probe and the call on the runner's own login", got)
	}
	// A key turn: through control's relay, which adds control's key.
	code, b := x.post("/api/v0/agents", map[string]any{"name": "OR", "harness": "claude",
		"access": "openrouter", "model": "anthropic/claude-haiku-5-5", "key_env": "AB_TEST_OR_KEY"})
	var ag struct {
		ID string `json:"id"`
	}
	if code != http.StatusCreated || json.Unmarshal(b, &ag) != nil || ag.ID == "" {
		t.Fatalf("create the OpenRouter agent: %d %s", code, b)
	}
	keySession, keyTurn := run(map[string]any{"agent": ag.ID})
	if got := snap(); len(got) != 4 || got[2] != "/v1/messages Bearer "+orKey || got[3] != got[2] {
		t.Fatalf("the vendor saw %v, want the key turn's probe and call with control's key", got)
	}

	events := func(session string) ([]event.Event, string) {
		code, b := x.get("/api/v0/sessions/" + session + "/events")
		if code != 200 {
			t.Fatalf("GET events: %d", code)
		}
		var page struct {
			Events []event.Event `json:"events"`
		}
		if err := json.Unmarshal(b, &page); err != nil {
			t.Fatal(err)
		}
		return page.Events, string(b)
	}
	wantAccount := harness.AccountKey(harness.Info{Name: "claude", Plan: harness.PlanOf("claude")},
		`{"email":"someone@example.com","orgId":"org-of-someone"}`)
	for _, c := range []struct {
		session, turn string
		own           bool
	}{{ownSession, ownTurn, true}, {keySession, keyTurn, false}} {
		var evs []event.Event
		var raw string
		// The runner's forward and the turn's end race the read: wait for
		// both calls' replies in control's record.
		waitForN(t, "the calls in control's record", 20*time.Second, func() bool {
			evs, raw = events(c.session)
			n := 0
			for _, e := range evs {
				if e.Kind == event.ModelResponded {
					n++
				}
			}
			return n >= 2
		})
		var requested, responded, plans, probes int
		for _, e := range evs {
			// The probe has no turn and names its run; every other call
			// event is the turn's (review t_efa3bbead6fe2aff P1: an
			// own-login turn's probe never reached control).
			if e.Probe {
				probes++
				if e.Turn != "" || e.Run != c.turn {
					t.Errorf("own %v: probe %s turn %q run %q", c.own, e.Kind, e.Turn, e.Run)
				}
			}
			switch e.Kind {
			case event.ModelRequested:
				requested++
			case event.ModelResponded:
				responded++
				if (e.Turn != c.turn && e.Run != c.turn) || e.CostUSD == nil || *e.CostUSD <= 0 {
					t.Errorf("own %v: model.responded turn %q run %q cost %v", c.own, e.Turn, e.Run, e.CostUSD)
				}
			case event.PlanUsage:
				plans++
				p := e.Plan
				if p.Subscription != "claude" || p.Window != "7d" || p.UsedPercent != 42 || p.Account != wantAccount ||
					!strings.HasPrefix(p.Runner, "run_") || p.Connection != "" || e.Turn != c.turn {
					t.Errorf("plan.usage %+v %+v", e, p)
				}
			}
		}
		if requested != 2 || responded != 2 || probes != 2 {
			t.Errorf("own %v: %d model.requested, %d model.responded, %d probe events in control's record, want 2 each",
				c.own, requested, responded, probes)
		}
		// Plan usage is read on the own login, from the entry's names only.
		// The two replies say the same, so they are one reading (plan.go).
		if want := map[bool]int{true: 1, false: 0}[c.own]; plans != want {
			t.Errorf("own %v: %d plan.usage, want %d", c.own, plans, want)
		}
		for _, secret := range []string{ownToken, orKey, "someone@example.com", "org-of-someone"} {
			if strings.Contains(raw, secret) {
				t.Errorf("own %v: control's record holds %q", c.own, secret)
			}
		}
	}
}
