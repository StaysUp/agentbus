package api

import (
	"encoding/json"
	"net"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/credentials"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/settings"
	"github.com/staysup/agentbus/store"
)

// GET /api/v0/subscriptions shows each connected subscription's latest
// plan usage per window, shortest window first, of its current connect
// only, and none for another harness. A reply on the connect before,
// stored after the new connect because its call was on the way, is left
// out: it may be another account's. Before, readings were kept by time
// against connected_at, and that one showed.
func TestSubscriptionsShowPlanUsage(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	clock := time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)
	subs := &credentials.Subscriptions{Dir: filepath.Join(dir, "subscriptions"), Now: func() time.Time { return clock }}
	connect := func() string {
		t.Helper()
		if err := subs.Put("claude", "fake-claude-token", 365*24*time.Hour); err != nil {
			t.Fatal(err)
		}
		c, err := subs.Credential(credentials.Need{Access: credentials.AccessSubscription, Harness: "claude"})
		if err != nil {
			t.Fatal(err)
		}
		return c.Connection
	}
	srv := httptest.NewUnstartedServer(nil)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	a, err := New(Config{Store: st, Token: token, Port: port, BaseURL: "http://127.0.0.1:" + port,
		Subscriptions: &credentials.Manager{Store: subs, Logins: map[string]credentials.Login{"claude": {}, "codex": {}}}})
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = a
	srv.Start()
	t.Cleanup(srv.Close)
	e := &env{srv: srv, api: a, store: st, port: port}

	reset := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	n := 0
	plan := func(at time.Time, sub, connection, window string, minutes int, used float64) {
		t.Helper()
		n++
		if _, _, err := st.Append(event.Event{ID: "p-" + strconv.Itoa(n), Kind: event.PlanUsage, Time: at, Vendor: "anthropic", Exchange: "x-1",
			Plan: &event.Plan{Subscription: sub, Connection: connection, Window: window, WindowMinutes: minutes, UsedPercent: used, ResetsAt: &reset, Status: "allowed"}}); err != nil {
			t.Fatal(err)
		}
	}
	usage := func() map[string][]PlanReading {
		t.Helper()
		resp, raw := do(t, e.req(t, "GET", "/api/v0/subscriptions", nil))
		if resp.StatusCode != 200 {
			t.Fatalf("%d %s", resp.StatusCode, raw)
		}
		var l SubscriptionList
		if err := json.Unmarshal([]byte(raw), &l); err != nil {
			t.Fatal(err)
		}
		out := map[string][]PlanReading{}
		for _, s := range l.Subscriptions {
			out[s.Harness] = s.Usage
		}
		return out
	}

	accountA := connect()
	plan(clock.Add(time.Minute), "claude", accountA, "5h", 300, 90)
	clock = clock.Add(10 * time.Minute)
	accountB := connect()
	if accountB == accountA {
		t.Fatal("a new connect kept its connection")
	}
	// A's call was on the way: its reply is stored after B connected.
	plan(clock.Add(time.Minute), "claude", accountA, "7d", 10080, 80)
	if u := usage()["claude"]; len(u) != 0 {
		t.Fatalf("account A's readings show under account B: %+v", u)
	}
	plan(clock.Add(2*time.Minute), "claude", accountB, "7d", 10080, 60)
	plan(clock.Add(3*time.Minute), "claude", accountB, "7d", 10080, 69)
	// The latest reading of A's 7d is stored after B's: it hides none of B's.
	plan(clock.Add(4*time.Minute), "claude", accountA, "7d", 10080, 81)
	plan(clock.Add(5*time.Minute), "codex", "c-codex", "primary", 300, 5) // codex is not connected

	got := usage()
	u := got["claude"]
	if len(u) != 1 || u[0].Window != "7d" || u[0].UsedPercent != 69 || u[0].WindowMinutes != 10080 ||
		u[0].ResetsAt == nil || !u[0].ResetsAt.Equal(reset) || u[0].Status != "allowed" || !u[0].ReadAt.Equal(clock.Add(3*time.Minute)) {
		t.Fatalf("claude usage: %+v", u)
	}
	if len(got["codex"]) != 0 {
		t.Fatalf("codex, not connected, shows usage: %+v", got["codex"])
	}

	// A 5h reading of B comes first.
	plan(clock.Add(6*time.Minute), "claude", accountB, "5h", 300, 38)
	if u := usage()["claude"]; len(u) != 2 || u[0].Window != "5h" || u[0].UsedPercent != 38 || u[1].Window != "7d" {
		t.Fatalf("claude usage: %+v", u)
	}
}

// A connected subscription with no reading shows usage_known: false in
// GET /api/v0/subscriptions, so an agent choosing by quota can tell
// "unknown" from "none". Once a reading arrives, usage_known is true.
// A disconnected subscription omits usage_known.
func TestSubscriptionsUsageKnown(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	clock := time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)
	subs := &credentials.Subscriptions{Dir: filepath.Join(dir, "subscriptions"), Now: func() time.Time { return clock }}

	srv := httptest.NewUnstartedServer(nil)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	a, err := New(Config{Store: st, Token: token, Port: port, BaseURL: "http://127.0.0.1:" + port,
		Subscriptions: &credentials.Manager{Store: subs, Logins: map[string]credentials.Login{"claude": {}, "codex": {}}}})
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = a
	srv.Start()
	t.Cleanup(srv.Close)
	e := &env{srv: srv, api: a, store: st, port: port}

	// 1. Connect claude, but no readings yet. Codex remains not connected.
	if err := subs.Put("claude", "fake-claude-token", 365*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	cred, err := subs.Credential(credentials.Need{Access: credentials.AccessSubscription, Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	account := cred.Connection

	resp, raw := do(t, e.req(t, "GET", "/api/v0/subscriptions", nil))
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, raw)
	}
	var rawMap struct {
		Subscriptions []map[string]any `json:"subscriptions"`
	}
	if err := json.Unmarshal([]byte(raw), &rawMap); err != nil {
		t.Fatal(err)
	}
	byHarness := map[string]map[string]any{}
	for _, s := range rawMap.Subscriptions {
		byHarness[s["harness"].(string)] = s
	}

	// Claude is connected with no readings: usage_known must be false, usage omitted
	claudeSub := byHarness["claude"]
	if claudeSub["connected"] != true {
		t.Fatalf("claude connected = %v, want true", claudeSub["connected"])
	}
	if claudeSub["usage_known"] != false {
		t.Fatalf("claude usage_known = %v, want false (raw: %v)", claudeSub["usage_known"], claudeSub)
	}
	if _, hasUsage := claudeSub["usage"]; hasUsage {
		t.Fatalf("claude has usage field, want omitted: %v", claudeSub["usage"])
	}

	// Codex is not connected: usage_known must be omitted
	codexSub := byHarness["codex"]
	if codexSub["connected"] != false {
		t.Fatalf("codex connected = %v, want false", codexSub["connected"])
	}
	if _, hasKnown := codexSub["usage_known"]; hasKnown {
		t.Fatalf("codex has usage_known, want omitted: %v", codexSub["usage_known"])
	}

	// 2. Add a reading for claude -> usage_known becomes true, usage present
	reset := clock.Add(5 * time.Hour)
	if _, _, err := st.Append(event.Event{ID: "p-1", Kind: event.PlanUsage, Time: clock, Vendor: "anthropic", Exchange: "x-1",
		Plan: &event.Plan{Subscription: "claude", Connection: account, Window: "5h", WindowMinutes: 300, UsedPercent: 42, ResetsAt: &reset}}); err != nil {
		t.Fatal(err)
	}

	resp, raw = do(t, e.req(t, "GET", "/api/v0/subscriptions", nil))
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, raw)
	}
	if err := json.Unmarshal([]byte(raw), &rawMap); err != nil {
		t.Fatal(err)
	}
	for _, s := range rawMap.Subscriptions {
		byHarness[s["harness"].(string)] = s
	}
	claudeSub = byHarness["claude"]
	if claudeSub["usage_known"] != true {
		t.Fatalf("claude usage_known = %v, want true", claudeSub["usage_known"])
	}
	if u, ok := claudeSub["usage"].([]any); !ok || len(u) != 1 {
		t.Fatalf("claude usage = %v, want 1 reading", claudeSub["usage"])
	}
}

// A turn token reads each connected subscription's plan usage on GET
// /api/v0/plan-usage, and the reply holds the usage and nothing
// else: no sign-in, key, expiry or connect. Every other subscription route,
// the list and every write, still refuses it. Before, the usage was only in
// the list, which a turn token may not read, so an agent could not see a
// limit coming before it asked for a review.
func TestTurnTokenReadsPlanUsageOnly(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	db, err := settings.OpenDB(filepath.Join(dir, settings.DBFile), nil)
	if err != nil {
		t.Fatal(err)
	}
	subs := &credentials.Subscriptions{Dir: filepath.Join(dir, "subscriptions")}
	const signIn, key = "fake-claude-sign-in-9f3a", "sk-ant-fake-key-77c1"
	if err := subs.Put("claude", signIn, 365*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := subs.SetKey(credentials.KeyNames[0], key); err != nil {
		t.Fatal(err)
	}
	c, err := subs.Credential(credentials.Need{Access: credentials.AccessSubscription, Harness: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(nil)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	grants := map[string]run.Grant{"abr_turn": {Session: "s1", Turn: "t1", Root: "s1"}}
	a, err := New(Config{Store: st, Token: token, Port: port, BaseURL: "http://127.0.0.1:" + port, Settings: db,
		RunnerTokens:  func(tok string) (run.Grant, bool) { g, ok := grants[tok]; return g, ok },
		Subscriptions: &credentials.Manager{Store: subs, Logins: map[string]credentials.Login{"claude": {}, "codex": {}}}})
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = a
	srv.Start()
	t.Cleanup(func() { srv.Close(); st.Close(); db.Close() })
	e := &env{srv: srv, api: a, store: st, port: port}

	reset := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	if _, _, err := st.Append(event.Event{ID: "p-1", Kind: event.PlanUsage, Time: time.Now(), Vendor: "anthropic", Exchange: "x-1",
		Plan: &event.Plan{Subscription: "claude", Connection: c.Connection, Window: "5h", WindowMinutes: 300, UsedPercent: 42, ResetsAt: &reset, Status: "allowed"}}); err != nil {
		t.Fatal(err)
	}

	code, out := callAs(t, e, "abr_turn", "GET", "/api/v0/plan-usage", "")
	if code != 200 {
		t.Fatalf("turn token on usage: %d %s", code, out)
	}
	for _, secret := range []string{signIn, key, "connected_at", "expires_at", "connect", "api_keys", "env_keys", "renews", "error"} {
		if strings.Contains(out, secret) {
			t.Errorf("usage reply holds %q: %s", secret, out)
		}
	}
	var got struct {
		Subscriptions []map[string]json.RawMessage `json:"subscriptions"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Subscriptions) != 1 {
		t.Fatalf("want claude only (codex is not connected): %s", out)
	}
	for f := range got.Subscriptions[0] {
		if f != "harness" && f != "usage" && f != "usage_known" {
			t.Errorf("usage reply has field %s: %s", f, out)
		}
	}
	var l PlanUsageList
	if err := json.Unmarshal([]byte(out), &l); err != nil {
		t.Fatal(err)
	}
	s := l.Subscriptions[0]
	if s.Harness != "claude" || !s.UsageKnown || len(s.Usage) != 1 || s.Usage[0].UsedPercent != 42 ||
		s.Usage[0].Status != "allowed" || s.Usage[0].ResetsAt == nil || !s.Usage[0].ResetsAt.Equal(reset) {
		t.Fatalf("usage: %+v", l)
	}

	// Every other subscription route refuses the turn token.
	n := 0
	for _, rt := range append(slices.Clone(subscriptionRoutes), keyRoutes()...) {
		if rt.op == "listPlanUsage" {
			continue
		}
		body := ""
		if rt.method == "PUT" || rt.method == "POST" {
			body = "{}"
		}
		p := strings.ReplaceAll(rt.path, "{id}", "claude")
		if code, out := callAs(t, e, "abr_turn", rt.method, p, body); code != 403 {
			t.Errorf("turn token on %s %s: %d %s", rt.method, p, code, out)
		}
		n++
	}
	if n < 7 {
		t.Fatalf("only %d other subscription routes", n)
	}
	// The key and the sign-in are still kept: no refused write reached them.
	if ks, _ := subs.KeyStatus(credentials.KeyNames[0]); !ks.Set {
		t.Error("a refused write removed the key")
	}
}
