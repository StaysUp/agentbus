package replay

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/staysup/agentbus/adapter/anthropic"
	"github.com/staysup/agentbus/body"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/store"
)

// A name in code that starts as an AgentBus key does (abs_path.relative_to) is none:
// a later turn reads what a tool printed of it as it was, and a prompt that holds it
// is found in the turn's request, so the turn is not refused.
func TestNamesInCodeAreReplayedAsWritten(t *testing.T) {
	const line = "rel = abs_path.relative_to(root)"
	for _, c := range []struct{ name, output, prompt string }{
		{"in a tool's output", line, "which word?"},
		{"in the prompt", "out", "why does " + line + " raise ValueError?"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rw := New(recordedTurns(t, c.output, c.prompt)).Rewrite("s", "t2", []byte(t2First(c.prompt)), allBetas)
			if rw.Refuse != nil {
				t.Fatalf("refused: %s", rw.Refuse.Body)
			}
			if !strings.Contains(string(rw.Body), line) {
				t.Errorf("the turn's request lacks %q:\n%s", line, rw.Body)
			}
		})
	}
}

// recordedTurns is a record kept as control keeps it: t1, whose tool printed output, and
// t2, which continues it with prompt.
func recordedTurns(t *testing.T, output, prompt string) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	now := time.Unix(1793858039, 0)
	for _, e := range []event.Event{
		{ID: "1", Kind: event.TurnStarted, Turn: "t1", Text: "remember the word kiwi"},
		{ID: "2", Kind: event.ModelRequested, Turn: "t1", Exchange: "x-1"},
		{ID: "3", Kind: event.ModelResponded, Turn: "t1", Exchange: "x-1", Status: 200, StopReason: "end_turn"},
		{ID: "4", Kind: event.RunEnded, Turn: "t1"},
		{ID: "5", Kind: event.TurnStarted, Turn: "t2", Text: prompt, ReplayFrom: "t1"},
	} {
		e.Session, e.Time = "s", now
		if _, _, err := st.Append(e); err != nil {
			t.Fatal(err)
		}
	}
	req, err := anthropic.Adapter{}.Split([]byte(strings.Replace(t1Last, `"text":"out"`, `"text":`+jsonQuote(output), 1)))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.KeepCall(body.Call{Exchange: "x-1", Session: "s", Vendor: "anthropic", Time: now, Request: req}); err != nil {
		t.Fatal(err)
	}
	if err := st.KeepReply(body.Reply{Exchange: "x-1", Status: 200, Stop: "end_turn", Time: now, Message: []byte(t1Reply)}); err != nil {
		t.Fatal(err)
	}
	return st
}
