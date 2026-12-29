package store

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/staysup/agentbus/event"
)

// An event whose origin's turn cannot be read back can never be stored, and
// says so; a store that is closed, or whose file fails, says nothing of the
// event.
func TestNeverStoredIsTheEventsFault(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Append(event.Event{ID: "asker", Kind: event.TurnStarted, Session: "s_a", Turn: "t_a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.w.Exec(`UPDATE events SET data = '{"id":"asker","turn":7}' WHERE turn = 't_a'`); err != nil {
		t.Fatal(err)
	}
	asked := event.Event{ID: "asked", Kind: event.TurnAsked, Turn: "t_b", Origin: &event.Origin{Kind: event.OriginAsked, Session: "s_a", Turn: "t_a"}}
	if _, err := s.AppendOnce(asked); !errors.Is(err, ErrNeverStored) {
		t.Fatalf("an unreadable origin: %v, want ErrNeverStored", err)
	}
	if _, err := s.w.Exec(`DROP TABLE call_turns`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendOnce(event.Event{ID: "call", Kind: event.ModelRequested, Session: "s", Turn: "t_c", Exchange: "x"}); err == nil || errors.Is(err, ErrNeverStored) {
		t.Fatalf("a fault of the file: %v, want another error", err)
	}
	s.Close()
	if _, err := s.AppendOnce(event.Event{ID: "late", Kind: event.TurnAsked, Turn: "t_d"}); err == nil || errors.Is(err, ErrNeverStored) {
		t.Fatalf("a closed store: %v, want another error", err)
	}
}
