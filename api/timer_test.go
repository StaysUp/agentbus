package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/jobs"
	"github.com/staysup/agentbus/queue"
)

// timerEnv is a jobs env on a clock the test moves, with a Copy agent, Writer,
// and a Direct one with no box, Open. Its turns' tokens are tok_<turn>.
type timerEnv struct {
	*env
	at time.Time
}

func newTimerEnv(t *testing.T) *timerEnv {
	t.Helper()
	x := &timerEnv{at: time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)}
	x.env = newJobsEnvAt(t, func() time.Time { return x.at })
	withAgents(t, x.env)
	jobTurnTokens(x.env)
	saveAgent(t, x.env, "POST", "/api/v0/agents", `{"name":"Writer","harness":"claude","access":"subscription","mode":"copy"}`)
	saveAgent(t, x.env, "POST", "/api/v0/agents", `{"name":"Open","harness":"claude","access":"subscription","mode":"direct","box":"none"}`)
	return x
}

func (x *timerEnv) register(t *testing.T, bearer, body string) (int, OnView, string) {
	t.Helper()
	code, raw := with(t, x.env, bearer, "POST", "/api/v0/ons", body)
	var v OnView
	_ = json.Unmarshal([]byte(raw), &v)
	return code, v, raw
}

// made is register of a timer that must be made.
func (x *timerEnv) made(t *testing.T, bearer, body string) OnView {
	t.Helper()
	code, v, raw := x.register(t, bearer, body)
	if code != http.StatusCreated || v.Event != queue.OnTimer {
		t.Fatalf("register: %d %s", code, raw)
	}
	return v
}

// after moves the clock on and runs the control loop's check, and says how many
// turns it started.
func (x *timerEnv) after(t *testing.T, d time.Duration) int {
	t.Helper()
	x.at = x.at.Add(d)
	n, err := x.q.FireTimers(queue.DefaultTeam, x.api.StartTimer)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := jobs.RecordDue(x.q, x.store, nil); err != nil {
		t.Fatal(err)
	}
	return n
}

// turns are the turns timer on started, oldest first.
func (x *timerEnv) turns(t *testing.T, on string) (out []queue.Job) {
	t.Helper()
	all, err := x.q.List(queue.DefaultTeam, queue.Filter{}, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range all {
		if j.Links.Fired != nil && j.Links.Fired.On == on {
			out = append(out, j)
		}
	}
	slices.SortFunc(out, func(a, b queue.Job) int { return a.Created.Compare(b.Created) })
	return out
}

func (x *timerEnv) keyID(t *testing.T) string {
	t.Helper()
	l, _ := listKeysAs(t, x.env, token)
	for _, k := range l.Keys {
		if k.Name == "test" {
			return k.ID
		}
	}
	t.Fatal("no test key")
	return ""
}

func (x *timerEnv) skips(t *testing.T) (out []event.Event) {
	return kindEvents(t, x.env, event.OnSkipped)
}

func (x *timerEnv) list(t *testing.T) []OnView {
	t.Helper()
	code, raw := with(t, x.env, token, "GET", "/api/v0/ons", "")
	var l OnList
	if code != http.StatusOK || json.Unmarshal([]byte(raw), &l) != nil {
		t.Fatalf("list: %d %s", code, raw)
	}
	return l.Ons
}

// A timer by hand: each due time opens a session of its own and starts the turn
// there, under the timer's key, and the turn says which timer and when. It is
// listed with what was sent, and removed as any on is.
func TestATimerStartsItsTurn(t *testing.T) {
	t.Parallel()
	x := newTimerEnv(t)
	v := x.made(t, token, `{"cron":"0 9 * * 1","timezone":"Europe/Belgrade","key":"test","turn":{"agent":"Writer","prompt":"look","timeout_minutes":20}}`)
	due := time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC)
	if v.Due == nil || !v.Due.Equal(due) || v.Key != x.keyID(t) || v.Starts == nil || *v.Starts != (OnTurn{Agent: "Writer", Prompt: "look", TimeoutMinutes: 20}) {
		t.Fatalf("made as %+v", v)
	}
	if got := x.list(t); len(got) != 1 || got[0].ID != v.ID || got[0].Cron != "0 9 * * 1" || got[0].Timezone != "Europe/Belgrade" {
		t.Fatalf("listed as %+v", got)
	}
	if n := x.after(t, due.Sub(x.at)); n != 1 {
		t.Fatalf("started %d", n)
	}
	if n := x.after(t, 30*time.Second); n != 0 {
		t.Fatalf("a second turn in the same minute")
	}
	j := x.turns(t, v.ID)[0]
	if j.Spec.Prompt != "look" || j.Spec.TimeLimit != 20*60 || j.Links.KeyName != "test" || j.Session == "" {
		t.Errorf("the turn: %+v %+v", j.Spec, j.Links)
	}
	_, raw := with(t, x.env, token, "GET", "/api/v0/turns/"+j.Turn, "")
	if !strings.Contains(raw, `"origin":{"kind":"on","on":"`+v.ID+`","due":"2026-12-28T08:00:00Z"}`) {
		t.Errorf("GET the turn: %s", raw)
	}
	if _, err := jobs.RecordDue(x.q, x.store, nil); err != nil {
		t.Fatal(err)
	}
	told := false
	for _, e := range kindEvents(t, x.env, event.TurnAsked) {
		told = told || e.Turn == j.Turn && e.Origin != nil && e.Origin.Kind == event.OriginOn && e.Origin.On == v.ID
	}
	if !told {
		t.Error("turn.asked does not name the timer")
	}
	reg := kindEvents(t, x.env, event.OnRegistered)
	if len(reg) != 1 || reg[0].On.Cron == "" || reg[0].On.Due == nil || !reg[0].On.Due.Equal(due) || reg[0].By == nil || reg[0].By.KeyName != "test" {
		t.Errorf("on.registered: %+v", reg)
	}
	if _, err := x.q.Cancel(queue.DefaultTeam, j.ID); err != nil {
		t.Fatal(err)
	}
	if n := x.after(t, 7*24*time.Hour-30*time.Second); n != 1 {
		t.Fatalf("the week after: %d", n)
	}
	if again := x.turns(t, v.ID); len(again) != 2 || again[0].Session == again[1].Session {
		t.Errorf("the two turns: %+v", again)
	}
	if code, raw := with(t, x.env, token, "DELETE", "/api/v0/ons/"+v.ID, ""); code != http.StatusNoContent {
		t.Fatalf("remove: %d %s", code, raw)
	}
	if len(x.list(t)) != 0 || x.after(t, 8*24*time.Hour) != 0 || len(x.skips(t)) != 0 {
		t.Error("a removed timer went on")
	}
}

// With session, every turn runs there, on its agent.
func TestATimerInASession(t *testing.T) {
	t.Parallel()
	x := newTimerEnv(t)
	code, first, raw := postTurnBody(t, x.env, `{"agent":"Writer","prompt":"hi"}`)
	if code != http.StatusAccepted {
		t.Fatalf("%d %s", code, raw)
	}
	if _, err := x.q.Cancel(queue.DefaultTeam, turnJob(t, x.env, first.Turn).ID); err != nil {
		t.Fatal(err)
	}
	v := x.made(t, token, fmt.Sprintf(`{"every":"30m","key":"test","turn":{"session":%q,"prompt":"more"}}`, first.Session))
	if v.Session != first.Session {
		t.Errorf("listed under session %q", v.Session)
	}
	if n := x.after(t, 30*time.Minute); n != 1 {
		t.Fatalf("started %d, skipped %+v", n, x.skips(t))
	}
	j := x.turns(t, v.ID)[0]
	if j.Session != first.Session || string(j.Spec.Scratch) != first.Session || j.Spec.AgentID != turnJob(t, x.env, first.Turn).Spec.AgentID {
		t.Errorf("the turn: session %s, %+v", j.Session, j.Spec)
	}
}

// What a timer may not be is refused as it is made, by name, and leaves nothing.
func TestTimersRefused(t *testing.T) {
	t.Parallel()
	x := newTimerEnv(t)
	before := leftNow(t, x.env)
	turn := `"turn":{"agent":"Writer","prompt":"hi"}`
	for _, c := range []struct {
		body string
		code int
		want string
	}{
		{`{"every":"30m","cron":"0 9 * * 1","timezone":"UTC","key":"test",` + turn + `}`, 400, timerOneOf},
		{`{"every":"30m","event":"turn.completed","key":"test",` + turn + `}`, 400, timerOneOf},
		{`{"key":"test",` + turn + `}`, 400, timerOneOf},
		{`{` + turn + `}`, 400, timerOneOf},
		{`{"event":"turn.completed","filter":{"session":"s_a"},` + turn + `}`, 400, timerNotEvent},
		{`{"event":"turn.completed","filter":{"session":"s_a"},"session":"s_b","key":"test"}`, 400, timerNotEvent},
		{`{"event":"turn.completed","turn":"t_1"}`, 410, "removed in 0.6.8"},
		{`{"every":"30s","key":"test",` + turn + `}`, 400, "every must be"},
		{`{"cron":"0 9 * * 1","key":"test",` + turn + `}`, 400, "timezone is required"},
		{`{"cron":"0 9 * *","timezone":"UTC","key":"test",` + turn + `}`, 400, "five fields"},
		{`{"cron":"0 0 30 2 *","timezone":"UTC","key":"test",` + turn + `}`, 400, "never comes"},
		{`{"every":"30m","timezone":"UTC","key":"test",` + turn + `}`, 400, "timezone goes with cron"},
		{`{"every":"30m","jitter":"5m","key":"test",` + turn + `}`, 400, `"jitter"`},
		{`{"every":"30m","report":"done","key":"test",` + turn + `}`, 400, "report does not go"},
		{`{"every":"30m",` + turn + `}`, 400, "key is required"},
		{`{"every":"30m","key":"nobody",` + turn + `}`, 400, timerBadKey},
		{`{"every":"30m","key":"test"}`, 400, timerBadTurn},
		{`{"every":"30m","key":"test","turn":"t_1"}`, 400, timerBadTurn},
		{`{"every":"30m","key":"test","turn":{"agent":"Writer","prompt":"hi","report":"none"}}`, 400, `"report"`},
		{`{"every":"30m","key":"test","turn":{"agent":"Writer","prompt":"hi","idempotency_key":"k"}}`, 400, `"idempotency_key"`},
		{`{"every":"30m","key":"test","turn":{"Agent":"Writer","prompt":"hi"}}`, 400, `"Agent"`},
		{`{"every":"30m","key":"test","turn":{"prompt":"hi"}}`, 400, timerNoAgent},
		{`{"every":"30m","key":"test","turn":{"agent":"Writer"}}`, 400, "prompt"},
		{`{"every":"30m","key":"test","turn":{"agent":"Nobody at all","prompt":"hi"}}`, 400, "Nobody at all"},
		{`{"every":"30m","key":"test","turn":{"agent":"shell","prompt":"ls"}}`, 400, timerNoShell},
		{`{"every":"30m","key":"test","turn":{"agent":"Writer","prompt":"hi","session":"s_none"}}`, 404, "no such session"},
		{`{"every":"30m","key":"test","turn":{"agent":"Writer","prompt":"hi","folder":"none"}}`, 400, "no folder named"},
		{`{"every":"30m","key":"test","turn":{"agent":"Writer","prompt":"hi","timeout_minutes":241}}`, 400, commandBadTimeout},
	} {
		var why Error
		code, _, raw := x.register(t, token, c.body)
		if _ = json.Unmarshal([]byte(raw), &why); code != c.code || !strings.Contains(why.Error, c.want) {
			t.Errorf("%s\n: %d %s, want %d with %q", c.body, code, raw, c.code, c.want)
		}
	}
	if now := leftNow(t, x.env); now != before {
		t.Errorf("left %+v, was %+v", now, before)
	}
}

// Who asks is the caller's own key, or one it made; and the turn is decided on
// that key, as it is made and each time it is due. A refusal is the timer's own
// skip, told once; no turn, session or refusal event is written, and the timer
// goes on when the key may again.
func TestATimerAsksWithItsKey(t *testing.T) {
	t.Parallel()
	x := newTimerEnv(t)
	narrow := makeKeyAs(t, x.env, token, "narrow")
	mine := makeKeyAs(t, x.env, narrow.Key, "mine")
	turn := `"turn":{"agent":"Writer","prompt":"hi"}`
	if code, _, raw := x.register(t, narrow.Key, `{"every":"1h","key":"`+x.keyID(t)+`",`+turn+`}`); code != 400 || !strings.Contains(raw, "one it made") {
		t.Errorf("the key above: %d %s", code, raw)
	}
	if code, _, raw := x.register(t, token, `{"every":"1h","key":"`+mine.ID+`",`+turn+`}`); code != 400 {
		t.Errorf("a key another key made: %d %s", code, raw)
	}
	x.made(t, narrow.Key, `{"every":"400m","key":"mine",`+turn+`}`)
	v := x.made(t, token, `{"every":"1h","key":"narrow",`+turn+`}`)
	if v.Key != narrow.ID {
		t.Fatalf("asks with %q", v.Key)
	}
	setLines := func(version int, lines string) {
		t.Helper()
		if code, raw := with(t, x.env, token, "PATCH", "/api/v0/keys/"+narrow.ID, fmt.Sprintf(`{"version":%d,"policy":%s}`, version, lines)); code != 200 {
			t.Fatalf("change the key: %d %s", code, raw)
		}
	}
	setLines(1, `{"forbid":[{"action":"startTurn","on":"Agent::Writer"}]}`)
	refusals, sessions := len(kindEvents(t, x.env, event.ActionRefused)), len(kindEvents(t, x.env, event.SessionCreated))
	if code, _, raw := x.register(t, token, `{"every":"1h","key":"narrow",`+turn+`}`); code != 403 || !strings.Contains(raw, "startTurn") {
		t.Errorf("made with a key that may not start it: %d %s", code, raw)
	}
	if n := len(kindEvents(t, x.env, event.ActionRefused)); n != refusals+1 {
		t.Errorf("a refused request wrote %d refusals", n-refusals)
	}
	for range 5 {
		if x.after(t, time.Hour) != 0 {
			t.Fatal("it started a turn its key may not")
		}
	}
	skips := x.skips(t)
	if len(skips) != 1 || skips[0].On.ID != v.ID || skips[0].On.Reason != queue.SkipRefused || !strings.Contains(skips[0].Error, "may not startTurn") {
		t.Fatalf("told %+v", skips)
	}
	if n := len(kindEvents(t, x.env, event.ActionRefused)); n != refusals+1 {
		t.Errorf("due times wrote %d refusals", n-refusals-1)
	}
	if n := len(kindEvents(t, x.env, event.SessionCreated)); n != sessions {
		t.Errorf("due times opened %d sessions", n-sessions)
	}
	for _, o := range x.list(t) {
		if o.ID == v.ID && (o.Skipped == nil || o.Skipped.Times != 5) {
			t.Errorf("it shows %+v", o.Skipped)
		}
	}
	setLines(2, `{}`)
	if x.after(t, time.Hour) != 1 {
		t.Errorf("once it may: %+v", x.skips(t))
	}
	if code, raw := with(t, x.env, token, "DELETE", "/api/v0/keys/"+narrow.ID, ""); code != 204 {
		t.Fatalf("revoke: %d %s", code, raw)
	}
	if got := x.list(t); len(got) != 0 {
		t.Errorf("left after its key: %+v", got)
	}
}

// The agent is gone when the timer is due: the record says why, once, and the
// timer stays.
func TestATimerWhoseAgentIsGone(t *testing.T) {
	t.Parallel()
	x := newTimerEnv(t)
	v := x.made(t, token, `{"every":"1h","key":"test","turn":{"agent":"Writer","prompt":"hi"}}`)
	id, ok := x.api.cfg.Agents.Named("Writer")
	if !ok {
		t.Fatal("no Writer")
	}
	if code, raw := with(t, x.env, token, "DELETE", "/api/v0/agents/"+string(id.ID), ""); code >= 300 {
		t.Fatalf("remove the agent: %d %s", code, raw)
	}
	for range 3 {
		if x.after(t, time.Hour) != 0 {
			t.Fatal("a turn of an agent that is gone")
		}
	}
	if s := x.skips(t); len(s) != 1 || s[0].On.Reason != queue.SkipRefused || !strings.Contains(s[0].Error, "Writer") {
		t.Errorf("told %+v", s)
	}
	if got := x.list(t); len(got) != 1 || got[0].ID != v.ID {
		t.Errorf("listed %+v", got)
	}
}

// A timer a turn in a copy makes reaches no further than the turn's own asks:
// no session outside its branch, no folder but its own, no agent that works in
// a folder as it is or without a box. What it may make starts as the key's own
// turn, not as that turn's ask: the turn hears nothing.
func TestATimerOfACopyTurnStaysInItsReach(t *testing.T) {
	t.Parallel()
	x := newTimerEnv(t)
	own, m := x.folderRef(t, namedDir(t, "own"))
	other, _ := x.folderRef(t, namedDir(t, "other"))
	person := x.makeSession(t, x.makeWorkspace(t, other, m, true))
	inCopy := x.makeSession(t, x.makeWorkspace(t, own, m, true))
	code, st, raw := postTurnBody(t, x.env, fmt.Sprintf(`{"session":%q,"agent":"Writer","prompt":"hi"}`, inCopy))
	if code != http.StatusAccepted {
		t.Fatalf("%d %s", code, raw)
	}
	tok := "tok_" + st.Turn
	key := turnJob(t, x.env, st.Turn).Spec.AgentKey
	timer := func(turn string) string { return `{"every":"1h","key":"` + key + `","turn":{` + turn + `}}` }
	for _, turn := range []string{
		fmt.Sprintf(`"prompt":"hi","agent":"Writer","session":%q`, person),
		fmt.Sprintf(`"prompt":"hi","agent":"Open","folder_ref":%q`, own),
		fmt.Sprintf(`"prompt":"hi","agent":"Writer","folder_ref":%q`, other),
		`"prompt":"hi","agent":"Open"`,
	} {
		if code, _, raw := x.register(t, tok, timer(turn)); code != 403 && code != 400 {
			t.Errorf("%s: %d %s", turn, code, raw)
		}
	}
	if code, _, raw := x.register(t, tok, `{"every":"1h","key":"test","turn":{"agent":"Writer","prompt":"hi"}}`); code != 400 {
		t.Errorf("with the person's key: %d %s", code, raw)
	}
	v := x.made(t, tok, timer(fmt.Sprintf(`"prompt":"hi","agent":"Writer","folder_ref":%q`, own)))
	if v.By == nil || v.By.Turn != st.Turn {
		t.Errorf("made by %+v", v.By)
	}
	ons := len(x.list(t))
	if n := x.after(t, time.Hour); n != 1 {
		t.Fatalf("started %d: %+v", n, x.skips(t))
	}
	if now := len(x.list(t)); now != ons {
		t.Errorf("%d ons, was %d: the turn hears of it", now, ons)
	}

	// The same reach holds when it is due: an agent changed to work in the
	// folder as it is starts nothing there.
	id, _ := x.api.cfg.Agents.Named("Writer")
	b := `{"name":"Writer","harness":"claude","access":"subscription","mode":"direct"}`
	if code, raw := with(t, x.env, token, "PUT", "/api/v0/agents/"+string(id.ID), b); code >= 300 {
		t.Fatalf("change the agent: %d %s", code, raw)
	}
	if _, err := x.q.Cancel(queue.DefaultTeam, x.turns(t, v.ID)[0].ID); err != nil {
		t.Fatal(err)
	}
	if n := x.after(t, time.Hour); n != 0 {
		t.Error("a timer of a turn in a copy started work in the folder itself")
	}
	if s := x.skips(t); len(s) != 1 || s[0].On.Reason != queue.SkipRefused || s[0].Error != turnBranchRefused {
		t.Errorf("told %+v", s)
	}
}

// Codex review t_4ff7740102c6737b, P1: what a copy turn's timer starts in
// scratch is still under that copy, a timer of a timer too, so none of it asks
// an agent that runs with no box. The same timer of a key's is under none.
func TestATimerInScratchKeepsTheCopysPromise(t *testing.T) {
	t.Parallel()
	x := newTimerEnv(t)
	own, m := x.folderRef(t, namedDir(t, "own"))
	code, st, raw := postTurnBody(t, x.env, fmt.Sprintf(`{"session":%q,"agent":"Writer","prompt":"hi"}`, x.makeSession(t, x.makeWorkspace(t, own, m, true))))
	if code != http.StatusAccepted {
		t.Fatalf("%d %s", code, raw)
	}
	openAsk := func(turn string) (int, string) {
		return with(t, x.env, "tok_"+turn, "POST", "/api/v0/turns", `{"agent":"Open","prompt":"hi"}`)
	}
	body := func(turn string) string {
		return `{"every":"1h","key":"` + turnJob(t, x.env, turn).Spec.AgentKey + `","turn":{"agent":"Writer","prompt":"hi"}}`
	}
	turn := st.Turn
	for depth := range 2 {
		v := x.made(t, "tok_"+turn, body(turn))
		if x.after(t, time.Hour) == 0 {
			t.Fatalf("depth %d: skipped %+v", depth, x.skips(t))
		}
		turn = x.turns(t, v.ID)[0].Turn
		if code, raw := openAsk(turn); code != http.StatusForbidden || !strings.Contains(raw, turnUnboxedRefused) {
			t.Errorf("depth %d: asked an agent with no box: %d %s", depth, code, raw)
		}
	}
	v := x.made(t, token, `{"every":"1h","key":"test","turn":{"agent":"Writer","prompt":"hi"}}`)
	if x.after(t, time.Hour) == 0 {
		t.Fatalf("skipped %+v", x.skips(t))
	}
	if code, raw := openAsk(x.turns(t, v.ID)[0].Turn); code != http.StatusAccepted {
		t.Errorf("under a key's timer: %d %s", code, raw)
	}
}

// Codex review t_4ff7740102c6737b, P2: a timer takes any prompt a turn takes.
func TestATimerTakesALongPrompt(t *testing.T) {
	t.Parallel()
	x := newTimerEnv(t)
	x.made(t, token, `{"every":"1h","key":"test","turn":{"agent":"Writer","prompt":"`+strings.Repeat("a", 200<<10)+`"}}`)
}
