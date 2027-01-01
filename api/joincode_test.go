package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/store"
)

const newBox, otherBox = "con_00000000000000aa", "con_00000000000000bb"

// joinCodeAs makes a join code with bearer key, for machine ("" for none).
func joinCodeAs(t *testing.T, e *env, key, machine string) string {
	t.Helper()
	body := ""
	if machine != "" {
		body = `{"machine":"` + machine + `"}`
	}
	code, raw := with(t, e, key, "POST", "/api/v0/runners/codes", body)
	var c JoinCode
	if code != http.StatusOK || json.Unmarshal([]byte(raw), &c) != nil || c.Code == "" {
		t.Fatalf("make a join code: %d %s", code, raw)
	}
	return c.Code
}

// joinWith asks to join machine with code, as agentbus join does.
func joinWith(t *testing.T, e *env, code, machine string) (int, jobs.LoginStarted, string) {
	t.Helper()
	b, _ := json.Marshal(jobs.LoginRequest{EnrollRequest: jobs.EnrollRequest{Name: "box", Protocol: jobs.ProtocolVersion,
		Capabilities: &queue.Capabilities{OS: "linux", Machine: machine}}, JoinCode: code})
	r := e.req(t, "POST", RunnerLoginPath, strings.NewReader(string(b)))
	r.Header.Del("Authorization")
	r.Header.Set("Content-Type", "application/json")
	resp, raw := do(t, r)
	var l jobs.LoginStarted
	if resp.StatusCode == http.StatusCreated && json.Unmarshal([]byte(raw), &l) != nil {
		t.Fatalf("join: %s", raw)
	}
	return resp.StatusCode, l, raw
}

// beats says control takes the runner's token.
func beats(t *testing.T, e *env, tok string) bool {
	t.Helper()
	code, raw := with(t, e, tok, "POST", "/api/v0/runner/heartbeat", `{"protocol":28}`)
	if code != http.StatusOK && code != http.StatusUnauthorized {
		t.Fatalf("heartbeat: %d %s", code, raw)
	}
	return code == http.StatusOK
}

// tellDue writes what the queue owes the record, as control does by itself.
func tellDue(t *testing.T, e *env) {
	t.Helper()
	if _, err := jobs.RecordDue(e.q, e.store, nil); err != nil {
		t.Fatal(err)
	}
}

func machinesOf(t *testing.T, e *env) RunnerList { return machinesAs(t, e, token) }

func machinesAs(t *testing.T, e *env, bearer string) RunnerList {
	t.Helper()
	code, raw := with(t, e, bearer, "GET", "/api/v0/runners", "")
	var l RunnerList
	if code != http.StatusOK || json.Unmarshal([]byte(raw), &l) != nil {
		t.Fatalf("list: %d %s", code, raw)
	}
	return l
}

// A code joins one machine, at once and once. What the machine gets is a
// runner's token, which opens nothing of the client API. The record names the
// machine and who made the code, after its request, and holds neither the code
// nor the token.
func TestAJoinCodeJoinsOneMachineOnce(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	k := makeKeyAs(t, e, token, "assistant")
	code := joinCodeAs(t, e, k.Key, "")
	status, l, raw := joinWith(t, e, code, newBox)
	if status != http.StatusCreated || l.Code != "" || !beats(t, e, l.Token) {
		t.Fatalf("join: %d %s", status, raw)
	}
	if code, raw := with(t, e, l.Token, "GET", RunnerLoginPath, ""); code != 200 || !strings.Contains(raw, `"state":"approved"`) {
		t.Fatalf("the request's state: %d %s", code, raw)
	}
	for _, path := range []string{"/api/v0/runners", "/api/v0/keys/me", "/api/v0/sessions"} {
		if code, raw := with(t, e, l.Token, "GET", path, ""); code != http.StatusUnauthorized {
			t.Errorf("GET %s with the machine's token: %d %s, want 401", path, code, raw)
		}
	}
	if status, _, raw := joinWith(t, e, code, otherBox); status != http.StatusUnauthorized {
		t.Fatalf("the code used twice: %d %s", status, raw)
	}
	if m := machinesOf(t, e); len(m.Runners) != 1 || m.Runners[0].ID != newBox || len(m.Pending) != 0 {
		t.Fatalf("machines: %+v", m)
	}
	tellDue(t, e)
	asked, enrolled := recorded(t, e, event.RunnerAsked), recorded(t, e, event.RunnerEnrolled)
	if len(asked) != 1 || len(enrolled) != 1 || enrolled[0].Runner != newBox || enrolled[0].By == nil || enrolled[0].By.KeyID != k.ID {
		t.Fatalf("record: asked %+v, enrolled %+v", asked, enrolled)
	}
	recs, err := e.store.After(0, store.Filter{}, 10000)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		if strings.Contains(string(r.Data), code) || strings.Contains(string(r.Data), l.Token) {
			t.Errorf("%s holds the code or the token: %s", r.Kind, r.Data)
		}
	}
}

// A join code is no way to act as its maker: the sign-in refuses it, and does
// not use it up. A sign-in code joins no machine, and is not used up either.
func TestJoinAndSignInCodesAreToldApart(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	join, signin := joinCodeAs(t, e, token, ""), e.api.NewSignInCode()
	if resp, body := trade(t, e.srv, join, "", nil); resp.StatusCode != http.StatusUnauthorized || strings.Contains(body, "token") {
		t.Fatalf("a join code at the sign-in: %d %s", resp.StatusCode, body)
	}
	if status, _, raw := joinWith(t, e, signin, newBox); status != http.StatusUnauthorized {
		t.Fatalf("a sign-in code at the join: %d %s", status, raw)
	}
	if resp, body := trade(t, e.srv, signin, "", nil); resp.StatusCode != 200 {
		t.Errorf("the sign-in code after: %d %s", resp.StatusCode, body)
	}
	if status, _, raw := joinWith(t, e, join, newBox); status != http.StatusCreated {
		t.Errorf("the join code after: %d %s", status, raw)
	}
}

// Many codes of one use push out none of the other.
func TestManyJoinCodesPushOutNoSignInCode(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	signin := e.api.NewSignInCode()
	for range jobs.MaxCodes + 1 {
		joinCodeAs(t, e, token, "")
	}
	if resp, body := trade(t, e.srv, signin, "", nil); resp.StatusCode != 200 {
		t.Errorf("a sign-in code after many join codes: %d %s", resp.StatusCode, body)
	}
	join := joinCodeAs(t, e, token, "")
	for range jobs.MaxCodes + 1 {
		e.api.NewSignInCode()
	}
	if status, _, raw := joinWith(t, e, join, newBox); status != http.StatusCreated {
		t.Errorf("a join code after many sign-in codes: %d %s", status, raw)
	}
}

func TestAJoinCodeExpires(t *testing.T) {
	t.Parallel()
	var now atomic.Int64
	now.Store(time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC).UnixNano())
	e := newJobsEnvAt(t, func() time.Time { return time.Unix(0, now.Load()) })
	early, late := joinCodeAs(t, e, token, ""), joinCodeAs(t, e, token, "")
	now.Add(int64(10*time.Minute - time.Second))
	if status, _, raw := joinWith(t, e, early, newBox); status != http.StatusCreated {
		t.Fatalf("a second before its expiry: %d %s", status, raw)
	}
	now.Add(int64(time.Second))
	if status, _, raw := joinWith(t, e, late, otherBox); status != http.StatusUnauthorized {
		t.Fatalf("at its expiry: %d %s", status, raw)
	}
}

// Who may make a code is who may approve a machine, asked as it is made and
// again as it is used: the maker's key, or one above it, revoked or narrowed in
// between, joins nothing.
func TestAJoinCodeIsHeldToItsMakersKey(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	const narrow = `{"version":1,"policy":{"forbid":[{"action":"approveMachine"}]}}`
	never := makeKeyAs(t, e, token, "never")
	if code, raw := with(t, e, token, "PATCH", "/api/v0/keys/"+never.ID, narrow); code != 200 {
		t.Fatalf("narrow: %d %s", code, raw)
	}
	if code, raw := with(t, e, never.Key, "POST", "/api/v0/runners/codes", ""); code != http.StatusForbidden || !strings.Contains(raw, "approveMachine") {
		t.Fatalf("a key that may approve no machine makes a code: %d %s", code, raw)
	}
	for name, change := range map[string]func(parent, key MadeKey) (int, string){
		"revoked":          func(_, k MadeKey) (int, string) { return with(t, e, token, "DELETE", "/api/v0/keys/"+k.ID, "") },
		"its parent ended": func(p, _ MadeKey) (int, string) { return with(t, e, token, "DELETE", "/api/v0/keys/"+p.ID, "") },
		"narrowed":         func(_, k MadeKey) (int, string) { return with(t, e, token, "PATCH", "/api/v0/keys/"+k.ID, narrow) },
		"its parent narrowed": func(p, _ MadeKey) (int, string) {
			return with(t, e, token, "PATCH", "/api/v0/keys/"+p.ID, narrow)
		},
	} {
		parent := makeKeyAs(t, e, token, "parent")
		k := makeKeyAs(t, e, parent.Key, "maker")
		join := joinCodeAs(t, e, k.Key, "")
		if code, raw := change(parent, k); code/100 != 2 {
			t.Fatalf("%s: %d %s", name, code, raw)
		}
		if status, _, raw := joinWith(t, e, join, newBox); status != http.StatusUnauthorized {
			t.Errorf("%s: joined with %d %s, want 401", name, status, raw)
		}
	}
	if m := machinesOf(t, e); len(m.Runners) != 0 {
		t.Fatalf("a machine joined: %+v", m.Runners)
	}
}

// A plain code adds a new machine only. Sent with the id of a machine control
// knows, listed or removed, it joins nothing, and the machine keeps its token.
// A code made for the machine moves it to the new sign-in, as an approval does,
// and lets in no other.
func TestAPlainJoinCodeTakesNoKnownMachine(t *testing.T) {
	t.Parallel()
	var now atomic.Int64
	now.Store(time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC).UnixNano())
	e := newJobsEnvAt(t, func() time.Time { return time.Unix(0, now.Load()) })
	if code, raw := with(t, e, token, "POST", "/api/v0/runners/codes", `{"machine":"`+newBox+`"}`); code != http.StatusNotFound {
		t.Fatalf("a code for a machine control does not know: %d %s", code, raw)
	}
	_, first, _ := joinWith(t, e, joinCodeAs(t, e, token, ""), newBox)
	if status, _, raw := joinWith(t, e, joinCodeAs(t, e, token, ""), newBox); status != http.StatusConflict {
		t.Errorf("a plain code with a listed machine's id: %d %s, want 409", status, raw)
	}
	if !beats(t, e, first.Token) {
		t.Fatal("the listed machine's token works no more")
	}
	tellDue(t, e)
	if n := len(recorded(t, e, event.RunnerEnrolled)); n != 1 {
		t.Errorf("%d runner.enrolled, want the first alone", n)
	}

	if status, _, raw := joinWith(t, e, joinCodeAs(t, e, token, newBox), otherBox); status != http.StatusForbidden {
		t.Errorf("another machine with its code: %d %s, want 403", status, raw)
	}
	status, second, raw := joinWith(t, e, joinCodeAs(t, e, token, newBox), newBox)
	if status != http.StatusCreated || !beats(t, e, second.Token) || beats(t, e, first.Token) {
		t.Fatalf("the machine again, with its code: %d %s", status, raw)
	}

	now.Add(int64(2 * queue.RunnerFresh))
	if code, raw := with(t, e, token, "POST", "/api/v0/runners/"+newBox+"/remove", ""); code != http.StatusNoContent {
		t.Fatalf("remove: %d %s", code, raw)
	}
	if status, _, raw := joinWith(t, e, joinCodeAs(t, e, token, ""), newBox); status != http.StatusConflict {
		t.Errorf("a plain code with a removed machine's id: %d %s, want 409", status, raw)
	}
	if status, _, raw := joinWith(t, e, joinCodeAs(t, e, token, newBox), newBox); status != http.StatusCreated {
		t.Errorf("a removed machine, with its code: %d %s", status, raw)
	}
}

// Of machines that use one code at once, one joins.
func TestMachinesWithOneCodeAtOnce(t *testing.T) {
	t.Parallel()
	e := newJobsEnv(t)
	code := joinCodeAs(t, e, token, "")
	const n = 8
	got := make(chan int, n)
	for i := range n {
		go func() {
			status, _, _ := joinWith(t, e, code, "con_000000000000000"+string(rune('0'+i)))
			got <- status
		}()
	}
	joined := 0
	for range n {
		if <-got == http.StatusCreated {
			joined++
		}
	}
	if m := machinesOf(t, e); joined != 1 || len(m.Runners) != 1 {
		t.Fatalf("%d joined, %d listed, want 1", joined, len(m.Runners))
	}
}

// With -url, a join code comes with the command to run on the machine, which
// starts with that address; with none it comes with no command, since control
// cannot know the address another machine opens it by.
func TestJoinCodeNamesTheURL(t *testing.T) {
	t.Parallel()
	for _, u := range []string{"", "https://ctl.test", "https://[2001:db8::1]:8443"} {
		e := newJobsEnv(t)
		e.api.cfg.URL = u
		code, raw := with(t, e, token, "POST", "/api/v0/runners/codes", "")
		var c JoinCode
		if code != http.StatusOK || json.Unmarshal([]byte(raw), &c) != nil || c.Code == "" {
			t.Fatalf("-url %q: %d %s", u, code, raw)
		}
		want := ""
		if u != "" {
			want = "agentbus join " + u + " -code-stdin"
		}
		if strings.Contains(u, "[") { // zsh reads brackets as a pattern
			want = "agentbus join '" + u + "' -code-stdin"
		}
		if c.Command != want || strings.Contains(c.Command, c.Code) {
			t.Errorf("-url %q: command %q, want %q", u, c.Command, want)
		}
	}
}
