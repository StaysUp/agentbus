//go:build integration

package api

import (
	"encoding/json"
	"testing"

	"github.com/staysup/agentbus/queue"
)

// The per-ask choice of when an asker hears back (his call, 0.6.11): a turn
// that opens a session says report done (the default: once, when the
// session's work is done), every (each turn) or none (no on; read the record).
// POST /api/v0/ons takes done or every, and GET /api/v0/ons shows it.
func TestOpenerChoosesWhenItHears(t *testing.T) {
	t.Parallel()
	e, dir := askEnv(t)
	p := e.firstTurn(t, gitRepo(t), "claude", "parent", true)
	ptok := tokenOf(t, dir, "parent")
	open := func(body string) string {
		t.Helper()
		code, out := as(t, e, ptok, "POST", "/api/v0/sessions", body)
		var sc SessionCreated
		if code != 201 || json.Unmarshal([]byte(out), &sc) != nil {
			t.Fatalf("open a session with %s: %d %s", body, code, out)
		}
		return sc.Session
	}
	over := func(session string) []OnView {
		t.Helper()
		code, out := as(t, e, ptok, "GET", "/api/v0/ons", "")
		var ons OnList
		if code != 200 || json.Unmarshal([]byte(out), &ons) != nil {
			t.Fatalf("list ons: %d %s", code, out)
		}
		var got []OnView
		for _, o := range ons.Ons {
			if o.Filter != nil && o.Filter.Session == session {
				got = append(got, o)
			}
		}
		return got
	}
	for _, c := range []struct{ body, want string }{
		{`{}`, queue.OnReportDone},
		{`{"report":"done"}`, queue.OnReportDone},
		{`{"report":"every"}`, queue.OnReportEvery},
	} {
		s := open(c.body)
		if ons := over(s); len(ons) != 1 || ons[0].Report != c.want || ons[0].Session != p.Session {
			t.Fatalf("a session opened with %s: ons %+v, want one reporting %s to %s", c.body, ons, c.want, p.Session)
		}
	}
	none := open(`{"report":"none"}`)
	if ons := over(none); len(ons) != 0 {
		t.Fatalf("a session opened with report none has ons %+v, want none", ons)
	}
	if code, out := as(t, e, ptok, "POST", "/api/v0/sessions", `{"report":"sometimes"}`); code != 400 {
		t.Fatalf("an unknown report: %d %s, want 400", code, out)
	}
	// The opener of the silent session may still choose to hear it, as any
	// on over a session it may read.
	code, out := as(t, e, ptok, "POST", "/api/v0/ons", `{"event":"turn.completed","filter":{"session":"`+none+`"},"report":"every"}`)
	var on OnView
	if code != 201 || json.Unmarshal([]byte(out), &on) != nil || on.Report != queue.OnReportEvery {
		t.Fatalf("an on reporting every: %d %s", code, out)
	}
	if code, out := as(t, e, ptok, "POST", "/api/v0/ons", `{"event":"turn.completed","filter":{"session":"`+none+`"}}`); code != 409 {
		t.Fatalf("a second on to the same session reporting otherwise: %d %s, want 409", code, out)
	}
	if code, out := as(t, e, ptok, "POST", "/api/v0/ons", `{"event":"turn.completed","filter":{"session":"`+none+`"},"report":"none"}`); code != 400 {
		t.Fatalf("an on reporting none: %d %s, want 400", code, out)
	}
	release(dir, "parent")
	waitEnded(t, e, p.Turn)
}
