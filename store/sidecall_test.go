package store

import (
	"testing"

	"github.com/staysup/agentbus/event"
)

// side marks an event as a side call's, as the gateway does on every event of
// an exchange whose request offered no tools.
func side(e event.Event) event.Event {
	e.Side = true
	return e
}

// A side call that comes after the agent's last answer is never the turn's
// reply: Claude Code 2.1.341's auto-mode check of a command (claude-sonnet-5,
// "<severity>N</severity>", seen 2026-12-13 in t_3ef57837010a04ee and
// 2026-12-15 against a local listener). The turn list, the single turn's
// text and the transcript all pair the reply with the turn's last call of its
// own line, and a side call still counts as one of its calls.
func TestSideCallIsNeverTheReply(t *testing.T) {
	s := newStore(t)
	mustAppend(t, s, started("s1", "t_side", "fetch example.com"))
	mustAppend(t, s, modelCall("s1", "t_side", "x1", "claude-opus-5-5"))
	mustAppend(t, s, modelReply("s1", "t_side", "x1", "Let me fetch it."))
	mustAppend(t, s, side(modelCall("s1", "t_side", "x2", "claude-sonnet-5")))
	mustAppend(t, s, side(modelReply("s1", "t_side", "x2", "<severity>5</severity>")))
	mustAppend(t, s, modelCall("s1", "t_side", "x3", "claude-opus-5-5"))
	mustAppend(t, s, modelReply("s1", "t_side", "x3", "The title is Example Domain."))
	mustAppend(t, s, side(modelCall("s1", "t_side", "x4", "claude-sonnet-5")))
	mustAppend(t, s, side(modelReply("s1", "t_side", "x4", "<severity>3</severity>")))

	if _, r, found, err := s.TurnText("s1", "t_side"); err != nil || !found || r != "The title is Example Domain." {
		t.Errorf("TurnText reply = %q (found %v, err %v), want the agent's own answer", r, found, err)
	}
	list, err := s.Turns(TurnQuery{Session: "s1", Limit: 10})
	if err != nil || len(list.Turns) != 1 {
		t.Fatalf("Turns = %+v, %v", list, err)
	}
	if got := list.Turns[0]; got.Model != "claude-opus-5-5" || got.ModelCalls != 4 {
		t.Errorf("listed turn: model %q calls %d, want the agent's last call's model and all 4 calls", got.Model, got.ModelCalls)
	}
	tr, err := s.Transcript("s1")
	if err != nil || len(tr) != 1 || tr[0].Reply != "The title is Example Domain." || tr[0].Model != "claude-opus-5-5" {
		t.Errorf("Transcript = %+v, %v, want the agent's own answer and model", tr, err)
	}
}

// A turn whose only calls are side calls has no reply of its own, and none is
// taken from a side call.
func TestOnlySideCallsGiveNoReply(t *testing.T) {
	s := newStore(t)
	mustAppend(t, s, started("s1", "t_only", "hi"))
	mustAppend(t, s, side(modelCall("s1", "t_only", "x1", "claude-sonnet-5")))
	mustAppend(t, s, side(modelReply("s1", "t_only", "x1", "<severity>5</severity>")))
	if _, r, found, err := s.TurnText("s1", "t_only"); err != nil || !found || r != "" {
		t.Errorf("TurnText reply = %q (found %v, err %v), want none", r, found, err)
	}
}

// A turn whose newest call is a side call the vendor refused, after which the
// harness stopped, failed for that refusal: it is the turn's reason, as a
// refusal of its own line is.
func TestRefusedSideCallIsTheFailureReason(t *testing.T) {
	s := newStore(t)
	mustAppend(t, s, started("s1", "t_fail", "fetch it"))
	mustAppend(t, s, modelCall("s1", "t_fail", "x1", "claude-opus-5-5"))
	mustAppend(t, s, modelReply("s1", "t_fail", "x1", "Let me fetch it."))
	mustAppend(t, s, side(modelCall("s1", "t_fail", "x2", "claude-sonnet-5")))
	r := side(modelReply("s1", "t_fail", "x2", ""))
	r.Status, r.Error = 429, "rate limited"
	mustAppend(t, s, r)
	exit := 1
	mustAppend(t, s, event.Event{ID: "rs", Kind: event.RunStarted, Session: "s1", Turn: "t_fail", Hold: "h1", Harness: "claude"})
	mustAppend(t, s, event.Event{ID: "re", Kind: event.RunEnded, Session: "s1", Turn: "t_fail", Hold: "h1", ExitCode: &exit, State: RunFailed})
	list, err := s.Turns(TurnQuery{Session: "s1", Limit: 10})
	if err != nil || len(list.Turns) != 1 {
		t.Fatalf("Turns = %+v, %v", list, err)
	}
	if got := list.Turns[0]; got.State != TurnFailed || got.Error != "rate limited" || got.Model != "claude-opus-5-5" {
		t.Errorf("turn: state %q error %q model %q, want failed for the side call's refusal, on the agent's model", got.State, got.Error, got.Model)
	}
}
