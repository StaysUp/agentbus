package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/staysup/agentbus/event"
)

// otherPrompt is the words lineCases' other program was started with.
const otherPrompt = "Reply with the single word OK."

// promptsOf reads each turn's prompt from m, as the service reads a run
// turn's turn.started.
func promptsOf(m map[string]string) func(session, turn string) (string, bool) {
	return func(_, turn string) (string, bool) {
		p, ok := m[turn]
		return p, ok
	}
}

// lineGateway is a gateway of tc's format over a vendor that answers
// tc.reply, reading each run turn's prompt from prompts.
func lineGateway(t *testing.T, tc lineCase, prompts map[string]string) (post func(turn, body string) []event.Event, g *Gateway, mem *event.Memory) {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body)
		w.Header().Set("Content-Type", tc.replyCT)
		io.WriteString(w, tc.reply)
	}))
	t.Cleanup(upstream.Close)
	u, _ := url.Parse(upstream.URL)
	mem = &event.Memory{}
	g = New(u, tc.a, mem)
	if prompts != nil {
		g.SetPrompts(promptsOf(prompts))
	}
	gw := httptest.NewServer(g)
	t.Cleanup(gw.Close)
	post = func(turn, body string) []event.Event {
		t.Helper()
		before := len(mem.Events())
		resp, err := rawClient().Post(gw.URL+"/s/s1/t/"+turn+tc.path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		io.ReadAll(resp.Body)
		resp.Body.Close()
		settled(t, g, "s1", turn)
		return mem.Events()[before:]
	}
	return post, g, mem
}

// sideOf says whether a call's events are marked side, and whether its
// reply ended the turn. Every event of one call carries the same mark.
func sideOf(t *testing.T, evs []event.Event) (side, ended bool) {
	t.Helper()
	seen := false
	for _, e := range evs {
		if e.Kind == event.ModelRequested {
			side, seen = e.Side, true
		}
		ended = ended || e.Kind == event.TurnCompleted
	}
	if !seen {
		t.Fatal("no model.requested")
	}
	for _, e := range evs {
		if e.Side != side {
			t.Errorf("%s: side %v, want the call's mark %v on every event", e.Kind, e.Side, side)
		}
	}
	return side, ended
}

// A hook that calls the model before the agent's first request, in a
// program of its own through the turn's gateway, never becomes the turn's
// line: its call offers tools, but it does not carry the turn's prompt, so
// it is a side call and ends no turn. The agent's own first request, which
// carries the prompt, fixes the line, and its calls are the turn's: each
// ends it, and a later call of the hook's program is still side. Issue
// #544, 2026-12-18: on main the hook's call became the line and every call
// of the agent's a side call.
func TestHookCallBeforeTheAgentIsSide(t *testing.T) {
	for _, tc := range lineCases {
		t.Run(tc.name, func(t *testing.T) {
			const turn = "t_7777777777777777"
			post, _, _ := lineGateway(t, tc, map[string]string{turn: tc.prompt})
			if side, ended := sideOf(t, post(turn, tc.other)); !side || ended {
				t.Errorf("the hook's call, first on the turn: side %v, ended the turn %v; want side, no end", side, ended)
			}
			for _, step := range []struct{ name, body string }{{"first", tc.main}, {"next", tc.again}} {
				if side, ended := sideOf(t, post(turn, step.body)); side || !ended {
					t.Errorf("the agent's %s call: side %v, ended the turn %v; want the turn's, ended", step.name, side, ended)
				}
			}
			if side, _ := sideOf(t, post(turn, tc.other)); !side {
				t.Error("the hook's program called again after the agent: not marked side")
			}
		})
	}
}

// A gateway that lost a turn's line (a restart, EndTurn, the bound) fixes it
// again from the agent's next request, which still carries the prompt; a
// call of another program in between is side, never the new line. Codex
// P2, 2026-12-17: the line lived only in memory, so after a restart the
// first call through, whoever made it, became the line.
func TestLineLetGoIsFixedAgainByThePrompt(t *testing.T) {
	for _, tc := range lineCases {
		t.Run(tc.name, func(t *testing.T) {
			const turn = "t_8888888888888888"
			prompts := map[string]string{turn: tc.prompt}
			post, _, _ := lineGateway(t, tc, prompts)
			if side, _ := sideOf(t, post(turn, tc.main)); side {
				t.Fatal("the agent's first call is marked side")
			}
			// The service restarted inside the turn: a gateway with no line.
			post, _, _ = lineGateway(t, tc, prompts)
			if side, ended := sideOf(t, post(turn, tc.other)); !side || ended {
				t.Errorf("another program's call, first after the restart: side %v, ended %v; want side, no end", side, ended)
			}
			if side, ended := sideOf(t, post(turn, tc.again)); side || !ended {
				t.Errorf("the agent's call after the restart: side %v, ended %v; want the turn's, ended", side, ended)
			}
		})
	}
}

// A turn whose prompt cannot be read has no line, so no call that offers
// tools is off it: the gateway goes on as before side calls of other
// programs were told apart, never marking the agent's own calls side.
func TestNoPromptNoLine(t *testing.T) {
	tc := lineCases[0]
	for name, prompts := range map[string]map[string]string{"no prompt source": nil, "no turn.started": {}, "an empty prompt": {"t_9999999999999999": " "}} {
		t.Run(name, func(t *testing.T) {
			post, _, _ := lineGateway(t, tc, prompts)
			for _, body := range []string{tc.other, tc.main} {
				if side, _ := sideOf(t, post("t_9999999999999999", body)); side {
					t.Error("a call that offers tools is marked side on a turn with no line")
				}
			}
		})
	}
}

// Control's relay takes the runner's gateway's word on the line
// (LineHeader) and keeps none of its own: the hook's call, first on the
// turn, is side in control's record, the agent's calls are not, and the
// vendor never gets the header. An agent's own LineHeader to its gateway
// goes nowhere.
func TestRelayTakesTheRunnersLine(t *testing.T) {
	for _, tc := range lineCases {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var seen []string
			vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.ReadAll(r.Body)
				mu.Lock()
				seen = append(seen, r.Header.Get(LineHeader))
				mu.Unlock()
				w.Header().Set("Content-Type", tc.replyCT)
				io.WriteString(w, tc.reply)
			}))
			defer vendor.Close()
			vu, _ := url.Parse(vendor.URL)
			ctlMem := &event.Memory{}
			ctl := New(vu, tc.a, ctlMem)
			defer ctl.Close()
			const turn = "t_6666666666666666"
			relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// As jobs/relay.go reads a runner's call.
				ctl.ServeRelayed(w, r, Relayed{Session: "s1", Turn: turn, Exchange: r.Header.Get(ExchangeHeader),
					Path: strings.TrimPrefix(r.URL.Path, "/relay"), Edited: EditedOf(r.Header.Get(EditedHeader)),
					OffLine: OffLineOf(r.Header.Get(LineHeader)),
					Header:  func(h http.Header) { h.Set("Authorization", "Bearer "+secret) }})
			}))
			defer relay.Close()
			ru, _ := url.Parse(relay.URL + "/relay")
			runMem := &event.Memory{}
			run := New(ru, tc.a, runMem)
			defer run.Close()
			run.SendExchange()
			run.SetPrompts(promptsOf(map[string]string{turn: tc.prompt}))
			gw := httptest.NewServer(run)
			defer gw.Close()
			// post returns control's record of the call and the runner's.
			post := func(body string) (ctlEvs, runEvs []event.Event) {
				t.Helper()
				cb, rb := len(ctlMem.Events()), len(runMem.Events())
				req, _ := http.NewRequest("POST", gw.URL+"/s/s1/t/"+turn+tc.path, strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set(LineHeader, LineOff) // the agent's own: goes nowhere
				resp, err := rawClient().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				io.ReadAll(resp.Body)
				resp.Body.Close()
				settled(t, run, "s1", turn)
				settled(t, ctl, "s1", turn)
				return ctlMem.Events()[cb:], runMem.Events()[rb:]
			}
			// Control's relay records the call, the runner's gateway the
			// turn's end.
			ctlEvs, runEvs := post(tc.other)
			if side, _ := sideOf(t, ctlEvs); !side {
				t.Error("control's record of the hook's call is not marked side")
			}
			for _, e := range runEvs {
				if e.Kind == event.TurnCompleted {
					t.Error("the hook's reply ended the turn")
				}
			}
			ctlEvs, runEvs = post(tc.main)
			if side, _ := sideOf(t, ctlEvs); side {
				t.Error("control's record of the agent's call is marked side")
			}
			ended := false
			for _, e := range runEvs {
				ended = ended || (e.Kind == event.TurnCompleted && !e.Side)
			}
			if !ended {
				t.Error("the agent's reply did not end the turn")
			}
			ctl.openMu.Lock()
			n := len(ctl.lines)
			ctl.openMu.Unlock()
			if n != 0 {
				t.Errorf("control's relay keeps %d lines, want none", n)
			}
			mu.Lock()
			defer mu.Unlock()
			for _, h := range seen {
				if h != "" {
					t.Errorf("the vendor got %s: %q", LineHeader, h)
				}
			}
		})
	}
}

// OffLineOf reads only its one word.
func TestOffLineOf(t *testing.T) {
	for v, want := range map[string]bool{"off": true, " off ": true, "": false, "on": false, "off,off": false, "OFF": false} {
		if got := OffLineOf(v); got != want {
			t.Errorf("OffLineOf(%q) = %v, want %v", v, got, want)
		}
	}
}
