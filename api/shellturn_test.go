package api

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/settings"
)

// An agent's shell turns sent at once to one new session, each with its own
// key: one is queued and every other gets the new-session 409, as one sent
// after it does (#159: the check read the session's turns before the queue
// wrote the job, and 8 of 8 were queued). The key that made the turn, sent
// again, gets that turn; the person's own line still runs in the session.
func TestAgentShellTurnsAtOnceMakeOne(t *testing.T) {
	e, q := shellEnv(t)
	// Each round is a new session and 8 turns let go at once. Whether two of
	// them overlap is up to the scheduler: on c9c03a0 the test failed 10 of 10
	// runs with -race, as make gate runs it, and 0 of 10 with -cpu 1.
	var session, made string
	var won int
	key := func(round, i int) string { return "r" + strconv.Itoa(round) + "k" + strconv.Itoa(i) }
	const rounds = 10
	for round := range rounds {
		code, out := callAs(t, e, "abr_direct", "POST", "/api/v0/sessions", `{"workspace":"ws_d"}`)
		var s struct{ Session string }
		if code != http.StatusCreated || json.Unmarshal([]byte(out), &s) != nil || s.Session == "" {
			t.Fatalf("new session: %d %s", code, out)
		}
		session = s.Session
		codes, bodies := make([]int, 8), make([]string, 8)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range codes {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				codes[i], bodies[i] = callAs(t, e, "abr_direct", "POST", "/api/v0/turns", shellLine(session, key(round, i)))
			}()
		}
		close(start)
		wg.Wait()
		won = -1
		for i, c := range codes {
			switch {
			case c == http.StatusAccepted && won < 0:
				won = i
			case c == http.StatusConflict && strings.Contains(bodies[i], shellNotFirst):
			default:
				t.Errorf("round %d, call %d: %d %s", round, i, c, bodies[i])
			}
		}
		jobs, err := q.List(queue.DefaultTeam, queue.Filter{Session: session, Kind: queue.KindTurn}, 100)
		if err != nil {
			t.Fatal(err)
		}
		if won < 0 || len(jobs) != 1 {
			t.Fatalf("round %d: answers %v; %d shell turns queued in the new session, want one", round, codes, len(jobs))
		}
		var first Started
		if err := json.Unmarshal([]byte(bodies[won]), &first); err != nil || first.Turn == "" {
			t.Fatalf("round %d: the made turn's answer: %s", round, bodies[won])
		}
		made = first.Turn
	}

	var again Started
	code, out := callAs(t, e, "abr_direct", "POST", "/api/v0/turns", shellLine(session, key(rounds-1, won)))
	if code != http.StatusAccepted || json.Unmarshal([]byte(out), &again) != nil || again.Turn != made || !again.Existing {
		t.Fatalf("the made turn's key sent again: %d %s, want 202 existing for %s", code, out, made)
	}
	code, out = callAs(t, e, token, "POST", "/api/v0/turns", `{"session":"`+session+`","agent":"shell","prompt":"ls"}`)
	if code != http.StatusAccepted {
		t.Fatalf("the person's own line in the session: %d %s", code, out)
	}
}

// shellEnv is an API with a queue of its own, where the grant abr_direct is
// an agent's turn in session s_d that may run "make gate".
func shellEnv(t *testing.T) (*env, *queue.Queue) {
	t.Helper()
	grants := map[string]run.Grant{}
	e, db := rulesEnv(t, grants)
	seedReach(t, e.store)
	q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	e.api.cfg.Queue = q
	// The person's key is a row of this queue, as main's keys are: a turn's
	// key no row holds is revoked (queue.Live).
	e.api.cfg.Keys = keysIn(q, token)
	asking, _, err := q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Session: "s_d",
		Workspace: ids.WorkspaceID("ws_d"), Harness: "claude", Prompt: "hi"}, queue.Links{})
	if err != nil {
		t.Fatal(err)
	}
	grants["abr_direct"] = run.Grant{Session: "s_d", Turn: asking.Turn, Root: "s_d"}
	if _, _, err := e.store.Append(event.Event{ID: "ev_x", Kind: event.TurnStarted, Time: time.Now().UTC(),
		Session: "s_d", Turn: asking.Turn, Harness: "claude", CommandsRun: true}); err != nil {
		t.Fatal(err)
	}
	p, _, _ := db.Policy()
	p.Allow = append(p.Allow, "make gate")
	if _, _, err := db.SetPolicy(p, settings.Any); err != nil {
		t.Fatal(err)
	}
	return e, q
}

// An agent's shell turn sent again while its first request is being made,
// as a client's retry can overlap it: the retry gets 202 and the same turn,
// and the new session holds that one turn. The early check read the key first
// and the session's turns after, so a retry whose first request made the turn
// between the two reads missed the key, then found that turn, and got the
// new-session 409 (review of #314: 1 in 200 rounds of 8 without -race).
func TestAgentShellTurnSentAgainMidCheckGetsTheSameTurn(t *testing.T) {
	e, q := shellEnv(t)
	code, out := callAs(t, e, "abr_direct", "POST", "/api/v0/sessions", `{"workspace":"ws_d"}`)
	var s struct{ Session string }
	if code != http.StatusCreated || json.Unmarshal([]byte(out), &s) != nil || s.Session == "" {
		t.Fatalf("new session: %d %s", code, out)
	}
	var firstCode int
	var firstOut string
	betweenShellReads = func() {
		betweenShellReads = nil
		firstCode, firstOut = callAs(t, e, "abr_direct", "POST", "/api/v0/turns", shellLine(s.Session, "k1"))
	}
	t.Cleanup(func() { betweenShellReads = nil })
	code, out = callAs(t, e, "abr_direct", "POST", "/api/v0/turns", shellLine(s.Session, "k1"))
	var first, again Started
	if firstCode != http.StatusAccepted || json.Unmarshal([]byte(firstOut), &first) != nil || first.Turn == "" {
		t.Fatalf("the first request: %d %s, want 202", firstCode, firstOut)
	}
	if code != http.StatusAccepted || json.Unmarshal([]byte(out), &again) != nil || again.Turn != first.Turn {
		t.Fatalf("the request sent again during the check: %d %s, want 202 for %s", code, out, first.Turn)
	}
	jobs, err := q.List(queue.DefaultTeam, queue.Filter{Session: s.Session, Kind: queue.KindTurn}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 {
		t.Fatalf("%d shell turns queued in the new session, want one", len(jobs))
	}
}

// shellLine is the body of an agent's shell turn in session, with key.
func shellLine(session, key string) string {
	return `{"session":"` + session + `","agent":"shell","prompt":"make gate","idempotency_key":"` + key + `"}`
}
