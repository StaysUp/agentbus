package api

import (
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/jobs"
)

// sessionScratchOwn is what session's session.created says of scratch own.
func sessionScratchOwn(t *testing.T, e *env, session string) bool {
	t.Helper()
	for _, ev := range kindEvents(t, e, event.SessionCreated) {
		if ev.Session == session {
			return ev.ScratchOwn
		}
	}
	t.Fatalf("no session.created of %s", session)
	return false
}

// A session asked for with scratch own says so on its session.created. A session that
// shares that scratch does not, nor does one with no scratch sent.
func TestScratchOwnIsRecorded(t *testing.T) {
	t.Parallel()
	e, grants := scratchEnv(t)
	runnerOf(t, e, machineA)
	code, _, raw := postTurnBody(t, e, `{"agent":"Writer","prompt":"hi","scratch":"own"}`)
	own := startedOf(t, code, raw)
	if !sessionScratchOwn(t, e, own.Session) {
		t.Fatal("scratch own is not on its session.created")
	}
	grants["tok_own"] = jobs.TurnGrant(turnJob(t, e, own.Turn))
	code, raw = callAs(t, e, "tok_own", "POST", "/api/v0/turns", `{"agent":"Writer","prompt":"help","scratch":"asker"}`)
	shared := startedOf(t, code, raw)
	if sp := turnJob(t, e, shared.Turn).Spec; string(sp.Scratch) != own.Session || sessionScratchOwn(t, e, shared.Session) {
		t.Errorf("scratch asker: %+v, session.created scratch own %v; want the owner's scratch, and no word of own", sp, sessionScratchOwn(t, e, shared.Session))
	}

	code, _, raw = postTurnBody(t, e, `{"agent":"Writer","prompt":"plain"}`)
	if plain := startedOf(t, code, raw); sessionScratchOwn(t, e, plain.Session) {
		t.Error("a key's scratch with no scratch sent says scratch own")
	}
}
