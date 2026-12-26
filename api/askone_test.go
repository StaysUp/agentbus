package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/ids"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/store"
)

// One call asks an agent: a turn's POST /api/v0/turns with an agent and a prompt
// does what its POST /api/v0/sessions and then POST /api/v0/turns do.

// askOneEnv is scratchEnv with a token of a turn in each place an asker works:
// tok_copy, tok_direct, tok_two (a copy of two folders), tok_scratch and
// tok_below (a scratch below a copy).
func askOneEnv(t *testing.T) (*env, map[string]run.Grant) {
	t.Helper()
	e, grants := scratchEnv(t)
	e.q.ReadMadeWith(e.store.Made) // as control wires it (jobs.New)
	give := func(tok, session string) {
		grants[tok] = run.Grant{Session: session, Turn: "t_" + tok, Root: session}
	}
	one, m := e.folderRef(t, namedDir(t, "one"))
	two, _ := e.folderRef(t, namedDir(t, "two"))
	give("tok_direct", e.makeSession(t, e.makeWorkspace(t, one, m, false)))
	resp, raw := do(t, e.req(t, "POST", "/api/v0/workspaces", strings.NewReader(fmt.Sprintf(
		`{"folders":[{"folder_ref":%q},{"folder_ref":%q}],"machine":%q,"mode":"copy"}`, one, two, m))))
	var ws struct{ Workspace string }
	if resp.StatusCode != http.StatusCreated || json.Unmarshal([]byte(raw), &ws) != nil {
		t.Fatalf("a workspace of two folders: %d %s", resp.StatusCode, raw)
	}
	give("tok_two", e.makeSession(t, ws.Workspace))
	code, _, raw := postTurnBody(t, e, `{"agent":"Writer","prompt":"hi"}`)
	give("tok_scratch", startedOf(t, code, raw).Session)
	scratchBelowCopy(t, e, grants, "tok_below")
	return e, grants
}

// agentIDOf is the id of the saved agent named name.
func agentIDOf(t *testing.T, e *env, name string) ids.AgentID {
	t.Helper()
	ag, ok := e.api.cfg.Agents.Named(name)
	if !ok {
		t.Fatalf("no agent %s", name)
	}
	return ag.ID
}

// askTwo is an ask by the two calls: the first refusal, or the turn's answer.
func askTwo(t *testing.T, e *env, tok string, agent ids.AgentID, report string) (int, string) {
	t.Helper()
	code, raw := callAs(t, e, tok, "POST", "/api/v0/sessions", fmt.Sprintf(`{"agent":%q,"report":%q}`, agent, report))
	if code != http.StatusCreated {
		return code, raw
	}
	var made CreateSessionResponse
	if err := json.Unmarshal([]byte(raw), &made); err != nil {
		t.Fatal(err)
	}
	return callAs(t, e, tok, "POST", "/api/v0/turns", fmt.Sprintf(`{"session":%q,"agent":%q,"prompt":"help"}`, made.Session, agent))
}

// asked is what an ask made, with what names only this ask left out.
type asked struct {
	Spec      queue.Spec
	Chain     queue.Chain
	Workspace event.Event // the workspace made for it, if any
	Created   event.Event
	Agent     ids.AgentID
	Report    string
	Ons       int
}

func askedOf(t *testing.T, e *env, raw string) asked {
	t.Helper()
	st := startedOf(t, http.StatusAccepted, raw)
	j := turnJob(t, e, st.Turn)
	out := asked{Spec: j.Spec, Chain: *j.Links.Chain}
	made := string(j.Spec.Workspace)
	mine := false
	recs, err := e.store.After(0, store.Filter{}, 100000)
	if err != nil {
		t.Fatal(err)
	}
	// The workspace's event is written before its session's.
	for _, r := range recs {
		var ev event.Event
		if err := json.Unmarshal(r.Data, &ev); err != nil {
			t.Fatal(err)
		}
		ev.ID, ev.Seq, ev.Time = "", 0, time.Time{}
		switch {
		case ev.Kind == event.WorkspaceCreated && ev.Workspace == made && ev.Origin != nil:
			mine, ev.Workspace = true, "new"
			out.Workspace = ev
		case ev.Kind == event.SessionCreated && ev.Session == st.Session:
			if mine {
				ev.Workspace = "new"
			}
			ev.Session = "asked"
			out.Created = ev
		}
	}
	if mine {
		out.Spec.Workspace = "new"
	}
	out.Spec.Session, out.Spec.RecordSeq = "asked", 0
	if out.Agent, _, err = e.store.SessionAgent(ids.SessionID(st.Session)); err != nil {
		t.Fatal(err)
	}
	ons, err := e.q.ListOns(queue.DefaultTeam)
	if err != nil {
		t.Fatal(err)
	}
	for _, on := range ons {
		if on.Filter.Session == st.Session {
			out.Report = on.Report + " to " + on.Session + " by " + on.Maker.Turn
			out.Ons++
		}
	}
	return out
}

// From every place an asker works, for an agent of each mode and a command
// line, one call makes what the two make, or is refused as they are.
func TestOneCallAsksAsTheTwoDo(t *testing.T) {
	t.Parallel()
	e, grants := askOneEnv(t)
	// Where each ask runs, as POST /api/v0/sessions has it: the asker's own
	// place, a workspace made for it, or refused.
	where := map[string]string{
		"tok_copy Writer": "own", "tok_copy Open": "own",
		"tok_direct Writer": "new", "tok_direct Open": "own",
		"tok_two Writer": "own", "tok_two Open": "own",
		"tok_scratch Writer": "own", "tok_scratch Open": "own",
		"tok_below Writer": "own", "tok_below Open": "refused",
	}
	for _, tok := range []string{"tok_copy", "tok_direct", "tok_two", "tok_scratch", "tok_below"} {
		for _, name := range []string{"Writer", "Open", "shell"} {
			for _, report := range []string{"done", "every", "none"} {
				t.Run(tok+" "+name+" "+report, func(t *testing.T) {
					id := ids.AgentID("shell")
					if name != "shell" {
						id = agentIDOf(t, e, name)
					}
					twoCode, two := askTwo(t, e, tok, id, report)
					before := leftNow(t, e)
					code, one := callAs(t, e, tok, "POST", "/api/v0/turns", fmt.Sprintf(`{"agent":%q,"prompt":"help","report":%q}`, id, report))
					if code != twoCode {
						t.Fatalf("one call: %d %s\nthe two: %d %s", code, one, twoCode, two)
					}
					if name == "shell" && code != http.StatusForbidden {
						t.Fatalf("a command line of a turn with no recorded limit: %d %s", code, one)
					}
					want := where[tok+" "+name]
					if code != http.StatusAccepted {
						if want != "refused" && name != "shell" {
							t.Fatalf("refused: %d %s", code, one)
						}
						if one != two {
							t.Errorf("one call is refused with %s, the two with %s", one, two)
						}
						if now := leftNow(t, e); now != before {
							t.Errorf("the refused call left %+v, was %+v", now, before)
						}
						return
					}
					a, b := askedOf(t, e, one), askedOf(t, e, two)
					aj, _ := json.MarshalIndent(a, "", " ")
					bj, _ := json.MarshalIndent(b, "", " ")
					if string(aj) != string(bj) {
						t.Errorf("one call made\n%s\nthe two made\n%s", aj, bj)
					}
					home, _, err := e.store.WorkspaceOf(ids.SessionID(grants[tok].Session))
					if err != nil {
						t.Fatal(err)
					}
					if own := a.Spec.Workspace == home; own != (want == "own") || (a.Spec.Workspace == "new") != (want == "new") {
						t.Errorf("it runs in %s, want %s (the asker's is %s)", a.Spec.Workspace, want, home)
					}
					if n := map[bool]int{true: 0, false: 1}[report == "none"]; a.Ons != n {
						t.Errorf("report %s made %d ons, want %d", report, a.Ons, n)
					}
				})
			}
		}
	}
}

// The same ask sent again with its key, at once or later, opens one session, in
// one workspace, with one on.
func TestOneCallAskSentTwiceOpensOneSession(t *testing.T) {
	t.Parallel()
	e, _ := askOneEnv(t)
	for _, tok := range []string{"tok_copy", "tok_direct", "tok_scratch"} {
		before := leftNow(t, e)
		body := `{"agent":"Writer","prompt":"help","idempotency_key":"k-twice"}`
		var wg sync.WaitGroup
		got := make([]string, 4)
		for i := range got {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r, _ := http.NewRequest("POST", e.srv.URL+"/api/v0/turns", strings.NewReader(body))
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Authorization", "Bearer "+tok)
				resp, err := http.DefaultClient.Do(r)
				if err != nil {
					return
				}
				defer resp.Body.Close()
				var st Started
				if resp.StatusCode == http.StatusAccepted && json.NewDecoder(resp.Body).Decode(&st) == nil {
					got[i] = st.Session + " " + st.Turn
				}
			}()
		}
		wg.Wait()
		code, raw := callAs(t, e, tok, "POST", "/api/v0/turns", body)
		last := startedOf(t, code, raw)
		for i, g := range got {
			if g != last.Session+" "+last.Turn {
				t.Errorf("%s: send %d answered %q, want %s %s", tok, i, g, last.Session, last.Turn)
			}
		}
		want := left{before.sessions + 1, before.workspaces, before.ons + 1}
		if tok == "tok_direct" {
			want.workspaces++
		}
		if now := leftNow(t, e); now != want || !last.Existing {
			t.Errorf("%s: five sends left %+v (existing %v), want %+v", tok, now, last.Existing, want)
		}
		if code, raw := callAs(t, e, tok, "POST", "/api/v0/turns", strings.Replace(body, `"prompt"`, `"report":"every","prompt"`, 1)); code != http.StatusConflict {
			t.Errorf("%s: the key with another report: %d %s", tok, code, raw)
		}
	}
}

// A refused ask leaves no session, workspace or on, and its key unused: by the
// request's own checks, and by the queue's, which come after the plan.
func TestOneCallAskRefusedLeavesNothing(t *testing.T) {
	t.Parallel()
	e, grants := askOneEnv(t)
	scope := queue.Asked{Key: "k-no", Scope: "session/" + grants["tok_direct"].Session}
	refused := func(name, body string, want int, says string) {
		t.Helper()
		before := leftNow(t, e)
		if code, raw := callAs(t, e, "tok_direct", "POST", "/api/v0/turns", body); code != want || !strings.Contains(raw, says) {
			t.Errorf("%s: %d %s, want %d %q", name, code, raw, want, says)
		}
		leftNothingAs(t, e, name, before, scope)
	}
	refused("a report that is none", `{"agent":"Writer","prompt":"hi","report":"often","idempotency_key":"k-no"}`, http.StatusBadRequest, "report must be")
	refused("a session with report", `{"session":"`+grants["tok_direct"].Session+`","prompt":"hi","report":"done","idempotency_key":"k-no"}`, http.StatusBadRequest, "report is for a first turn")
	refused("no such agent", `{"agent":"Nobody","prompt":"hi","idempotency_key":"k-no"}`, http.StatusBadRequest, "not a saved agent")
	for i := 0; ; i++ {
		if _, _, err := e.q.Create(queue.DefaultTeam, queue.KindTurn, "", queue.Spec{Harness: "claude", Folder: "/x", Prompt: "fill"}, queue.Links{}); err == queue.ErrFull {
			break
		} else if err != nil || i > queue.MaxQueued {
			t.Fatalf("filling the queue: %v after %d", err, i)
		}
	}
	refused("a full queue", `{"agent":"Writer","prompt":"hi","idempotency_key":"k-no"}`, http.StatusTooManyRequests, "too many turns")
}

// An ask needs what both calls ask of the turn's key: createSession, and
// startTurn on the agent. One that names a folder has needed startTurn alone
// since 0.7.1, and still does.
func TestOneCallAskNeedsWhatTheTwoNeed(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		forbid string
		folder int
	}{
		"createSession": {`{"action":"createSession"}`, http.StatusAccepted},
		"startTurn":     {`{"action":"startTurn","on":"Agent::Writer"}`, http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newJobsEnv(t)
			withAgents(t, e)
			jobTurnTokens(e)
			saveAgentBody(t, e, `{"name":"Writer","harness":"claude","access":"subscription","mode":"copy"}`)
			lead := saveAgentBody(t, e, `{"name":"Lead","harness":"claude","access":"subscription","mode":"copy","policy":{"forbid":[`+c.forbid+`]}}`)
			ref, m := e.folderRef(t, namedDir(t, "held"))
			tok := "tok_" + startTurnOf(t, e, e.makeSession(t, e.makeWorkspace(t, ref, m, true)), lead)
			before := leftNow(t, e)
			twoCode, two := askTwo(t, e, tok, agentIDOf(t, e, "Writer"), "done")
			if name == "startTurn" {
				before = leftNow(t, e) // the two leave a session with no turn
			}
			code, one := callAs(t, e, tok, "POST", "/api/v0/turns", `{"agent":"Writer","prompt":"help"}`)
			if code != http.StatusForbidden || twoCode != code || one != two || !strings.Contains(one, name) {
				t.Errorf("one call: %d %s\nthe two: %d %s", code, one, twoCode, two)
			}
			if now := leftNow(t, e); now != before {
				t.Errorf("the refused ask left %+v, was %+v", now, before)
			}
			if code, raw := callAs(t, e, tok, "POST", "/api/v0/turns", `{"agent":"Writer","folder":"held","prompt":"help"}`); code != c.folder {
				t.Errorf("an ask that names a folder: %d %s, want %d", code, raw, c.folder)
			}
		})
	}
}

// A request that sends no report is named as 0.7.5 named it, so a retry sent
// after an upgrade finds its turn.
func TestTurnFingerprintWithNoReportIsTheOldOne(t *testing.T) {
	t.Parallel()
	b := TurnRequest{Agent: "a", Prompt: "p", TimeoutMinutes: 3}
	q := strconv.Quote
	old := requestHash("turn request", "session="+q(""), "agent="+q("a"), "prompt="+q("p"), "model="+q(""), "timeout_minutes=3",
		"folder="+q(""), "folder_ref="+q(""), "on="+q(""))
	if turnFingerprint(b) != old {
		t.Error("a request with no report is named another way than 0.7.5 named it")
	}
}
