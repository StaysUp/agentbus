package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/policy"
	"github.com/staysup/agentbus/queue"
)

// An on over a session is asked again each time whether its key may watch it, whoever made
// it and wherever it delivers.

// hearing is who hears Alice's or the root's session in the tests below.
type hearing struct {
	*makerEnv
	refused []string
}

func newHearing(t *testing.T) *hearing {
	t.Helper()
	x := &hearing{makerEnv: newMakerEnv(t)}
	x.q.ReportRefusedWith(func(on, session string, _ queue.Job, why string) {
		x.refused = append(x.refused, on+" "+session+" "+why)
	})
	return x
}

// told is the prompts that delivered a result of watched into session.
func (x *hearing) told(t *testing.T, watched, session string) (out []string) {
	t.Helper()
	for _, j := range x.jobs(t) {
		if of := j.Links.ResultOf; j.Session == session && of != nil && of.Session == watched {
			out = append(out, j.Spec.Prompt)
		}
	}
	return out
}

// says ends a new turn of session, asked by bearer, with reply.
func (x *hearing) says(t *testing.T, bearer, session, reply string) {
	t.Helper()
	st := x.turnBy(t, bearer, `{"session":"`+session+`","prompt":"go on"}`)
	x.finish(t, turnJob(t, x.env, st.Turn), reply, "")
	x.hear(t)
	x.loop(t)
}

// hear fires the ons as control does: each delivery runs on the agent of the session it
// goes to.
func (x *hearing) hear(t *testing.T) {
	t.Helper()
	x.settle(t)
	_, err := x.q.FireWatchOns(queue.DefaultTeam, x.reads, nil, nil, func(session ids.SessionID, asking queue.Spec) (queue.Spec, string, error) {
		id, _, err := x.store.SessionAgent(session)
		if err != nil {
			return asking, "", err
		}
		ag, err := x.api.cfg.Agents.Get(id)
		asking.AgentID, asking.AgentName = id, ag.Name
		return asking, "", err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Ons made when any key could watch any session, as before 0.8.0: Bob's own and one of his
// agent's turn, over Alice's session, tell him nothing of it, with either report. Alice's
// own on over it goes on.
func TestAnOnOverAnothersSessionTellsNothing(t *testing.T) {
	t.Parallel()
	for _, report := range []string{queue.OnReportEvery, queue.OnReportDone} {
		x := newHearing(t)
		watched := x.painter.Session
		x.finish(t, turnJob(t, x.env, x.painter.Turn), "first", "")
		x.loop(t)
		old := func(to string, maker queue.Maker) string {
			on, err := x.q.RegisterWatchOn(queue.DefaultTeam, queue.OnTurnCompleted, queue.OnFilter{Session: watched}, to, report, "", maker, x.store.Last())
			if err != nil {
				t.Fatal(err)
			}
			return on.ID
		}
		key := old(x.trowel.Session, queue.MakerOf(queue.Cause{}, "", "", x.bob.key.ID))
		turn := old(x.mason.Session, queue.MakerOf(queue.Cause{}, x.mason.Session, x.mason.Turn, ""))
		old(x.easel.Session, queue.MakerOf(queue.Cause{}, "", "", x.alice.key.ID))
		x.says(t, x.alice.key.Key, watched, "a word of hers")
		for on, to := range map[string]string{key: x.trowel.Session, turn: x.mason.Session} {
			if got := x.told(t, watched, to); len(got) != 0 {
				t.Errorf("report %s: Bob is told %q", report, got)
			}
			if n := strings.Count(strings.Join(x.refused, "\n"), on+" "+to+" the policy refuses registerOn"); n != 1 {
				t.Errorf("report %s: refused %d times: %q", report, n, x.refused)
			}
		}
		if got := x.told(t, watched, x.easel.Session); len(got) != 1 || !strings.Contains(got[0], "a word of hers") {
			t.Errorf("report %s: Alice is told %q", report, got)
		}
	}
}

// An on over a session shared for it delivers while it is shared, not after, and again
// once it is shared again: what ended meanwhile stays unsaid.
func TestAnOnEndsWithTheShare(t *testing.T) {
	t.Parallel()
	x := newHearing(t)
	watched, root, to := x.rook.Session, x.keyID(t), x.trowel.Session
	x.finish(t, turnJob(t, x.env, x.rook.Turn), "first", "")
	x.loop(t)
	shared := allowing(policy.Rule{Action: "read", On: "Session::" + watched}, policy.Rule{Action: "registerOn", On: "Session::" + watched})
	x.lines(t, root, shared)
	code, _, raw := x.register(t, x.bob.key.Key, `{"event":"turn.completed","filter":{"session":"`+watched+`"},"session":"`+to+`","report":"every"}`)
	if code != http.StatusCreated {
		t.Fatalf("on: %d %s", code, raw)
	}
	for _, s := range []struct {
		word  string
		lines policy.Spec
		told  int
	}{{"while shared", shared, 1}, {"after the share", policy.Root(), 1}, {"shared again", shared, 2}} {
		x.lines(t, root, s.lines)
		x.says(t, token, watched, s.word)
		got := x.told(t, watched, to)
		if len(got) != s.told {
			t.Errorf("%s: told %d times, want %d: %q", s.word, len(got), s.told, got)
		}
		if strings.Contains(strings.Join(got, "\n"), "after the share") {
			t.Errorf("%s: told what was not shared: %q", s.word, got)
		}
	}
	if len(x.refused) != 1 {
		t.Errorf("refused: %q", x.refused)
	}
}

// The lines of the maker's key are asked too, of an on a turn made as of one a key made: a
// session still shared, which they allow no more, tells nothing.
func TestAnOnEndsWithItsKeysOwnLines(t *testing.T) {
	t.Parallel()
	for _, report := range []string{queue.OnReportEvery, queue.OnReportDone} {
		x := newHearing(t)
		watched, mason := x.rook.Session, turnJob(t, x.env, x.mason.Turn).Spec.AgentKey
		// Shared before any turn starts: a turn keeps the lines it started with.
		x.lines(t, x.keyID(t), allowing(policy.Rule{Action: "read", On: "Session::" + watched}, policy.Rule{Action: "registerOn", On: "Session::" + watched}))
		x.finish(t, turnJob(t, x.env, x.rook.Turn), "first", "")
		x.loop(t)
		body := `{"event":"turn.completed","filter":{"session":"` + watched + `"},"report":"` + report + `","session":"`
		hears := map[string]string{x.mason.Session: "tok_" + x.mason.Turn, x.trowel.Session: x.bob.key.Key}
		for to, bearer := range hears {
			if code, _, raw := x.register(t, bearer, body+to+`"}`); code != http.StatusCreated {
				t.Fatalf("on by %.5s, report %s: %d %s", bearer, report, code, raw)
			}
		}
		x.says(t, token, watched, "while allowed")
		for _, id := range []string{mason, x.bob.key.ID} {
			x.lines(t, id, policy.Spec{Allow: []policy.Rule{{Action: "startTurn"}}})
		}
		x.says(t, token, watched, "no more")
		for to := range hears {
			if got := x.told(t, watched, to); len(got) != 1 || !strings.Contains(got[0], "while allowed") {
				t.Errorf("report %s, into %s: told %q", report, to, got)
			}
		}
	}
}

// The reply to a turn's own ask comes back whatever the lines of its agent's key say of
// watching: it is its own session, and it did not ask to watch it.
func TestAReplyComesBackWithoutRegisterOn(t *testing.T) {
	t.Parallel()
	x := newHearing(t)
	x.lines(t, turnJob(t, x.env, x.easel.Turn).Spec.AgentKey, policy.Spec{Allow: policy.Root().Allow, Forbid: []policy.Rule{{Action: "registerOn"}}})
	asked := x.turnBy(t, "tok_"+x.easel.Turn, `{"agent":"Painter","prompt":"look"`+x.place("tok_"+x.easel.Turn)+`}`)
	x.finish(t, turnJob(t, x.env, asked.Turn), "the answer", "")
	x.loop(t)
	for _, j := range x.jobs(t) {
		if j.Session == x.easel.Session && strings.Contains(j.Spec.Prompt, "the answer") {
			return
		}
	}
	t.Errorf("the reply did not come back: %q", x.refused)
}
